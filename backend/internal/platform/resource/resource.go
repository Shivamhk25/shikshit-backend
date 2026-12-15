// Package resource is the engine behind master-data resources (rooms, academic years, classes, ...). A resource is
// described by a Spec; the engine provides list (paging, sorting, search, filters), get, create, replace and soft
// delete, each in an institute-bound transaction with the audit row written in the same transaction.
//
// What stays in the resource's own package: its types, validation (Normalise) and, where needed, a Check that runs
// inside the write transaction (for example "the academic year must exist"). Everything else is shared, so a new
// resource is a table, a Spec and a few dozen lines instead of a copy of an existing service.
package resource

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the row does not exist in this institute (or was deleted).
var ErrNotFound = errors.New("resource: not found")

// InUseError means a delete was refused because other live records still depend on the row. The API answers 409.
type InUseError struct{ Message string }

func (e InUseError) Error() string { return "resource: in use: " + e.Message }

// ConflictError means a replace or a delete was refused because of the record's state (for example "a diary entry can
// only be changed on its own day"). Resources generated with conflicts=True answer 409 with Code.
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "resource: conflict: " + e.Code }

// Scanner is satisfied by pgx rows.
type Scanner interface{ Scan(dest ...any) error }

// Cond is one extra WHERE condition. SQL uses "?" for each argument; the engine numbers them.
type Cond struct {
	SQL  string
	Args []any
}

// Spec describes a resource. T is the stored row, I the input of create and replace.
type Spec[T, I any] struct {
	Table string // table name; must have id, tenant_id, created_by, updated_by, deleted_at
	// Names used in the audit trail: Action prefix ("rooms" -> rooms.create) and ResourceType ("room").
	Action, ResourceType string

	// Columns is the SELECT list, in the order Scan reads it. Scan must read exactly those columns.
	Columns string
	Scan    func(Scanner) (T, error)
	ID      func(T) string

	// WriteColumns are the columns set by create and replace, in the order Args returns their values.
	WriteColumns []string
	Args         func(I) []any

	// SearchColumns are matched with a case-insensitive "contains" when a search text is given.
	SearchColumns []string
	Sorts         crud.Sorts
	DefaultSort   string

	// Normalise cleans and validates input; it returns crud.FieldErrors for the client to show.
	Normalise func(I) (I, error)
	// Check runs inside the write transaction after Normalise (for existence or cross-field rules). id is empty on
	// create. Optional.
	Check func(ctx context.Context, tx pgx.Tx, id string, in I) error
	// AfterWrite runs inside the create or replace transaction, after the row is written and before its audit row, with
	// the id of the written row. Use it for a change to another record that must be saved together with this one.
	// Optional.
	AfterWrite func(ctx context.Context, tx pgx.Tx, actor audit.Actor, id string, in I) error
	// BeforeDelete runs inside the delete transaction; return InUseError to refuse. Optional.
	BeforeDelete func(ctx context.Context, tx pgx.Tx, id string) error
	// Constraints maps a database constraint name to the field error to show when it is violated.
	Constraints map[string]crud.FieldError
	// Restrict narrows what a caller may read, from limits the access check put on the context (package scope).
	// It applies to ListAudited and View, the reads the API serves. ok=false means no limit. Optional.
	Restrict func(ctx context.Context) (c Cond, ok bool)
	// AuditView returns what the audit trail keeps of a record on create, update and delete (Before and After). Use it
	// when a record holds free text about a person that must not be copied into the trail. Nil keeps the whole record.
	AuditView func(T) any
}

// auditView is the record as the audit trail stores it.
func (s Store[T, I]) auditView(v T) any {
	if s.Spec.AuditView != nil {
		return s.Spec.AuditView(v)
	}
	return v
}

// Store runs a Spec against the database.
type Store[T, I any] struct {
	DB   tenancy.Beginner
	Spec Spec[T, I]
}

type listScanner struct {
	rows  pgx.Rows
	total *int
}

func (l listScanner) Scan(dest ...any) error { return l.rows.Scan(append(dest, l.total)...) }

func (s Store[T, I]) fieldError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if fe, ok := s.Spec.Constraints[pg.ConstraintName]; ok {
			return crud.FieldErrors{fe}
		}
	}
	return err
}

// List returns one page. extra are additional filters already validated by the caller.
func (s Store[T, I]) List(ctx context.Context, q crud.ListQuery, extra ...Cond) (crud.Page[T], error) {
	var page crud.Page[T]
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		page, err = s.listIn(ctx, tx, q, extra)
		return err
	})
	return page, err
}

// ListAudited is List for personal data: the read and its audit row (action "<action>.list", with meta as the
// "after" snapshot) commit together, and a failed audit write fails the read. meta must describe the request (paging,
// filters), never carry the records or the free text the person searched for.
func (s Store[T, I]) ListAudited(ctx context.Context, actor audit.Actor, meta any, q crud.ListQuery, extra ...Cond) (crud.Page[T], error) {
	var page crud.Page[T]
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		if page, err = s.listIn(ctx, tx, q, s.restricted(ctx, extra)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: s.Spec.Action + ".list", ResourceType: s.Spec.ResourceType, After: meta})
	})
	return page, err
}

// TooManyError is returned by ExportAudited when more rows match than the export allows. Nothing is returned or audited.
type TooManyError struct{ Limit, Total int }

func (e TooManyError) Error() string {
	return fmt.Sprintf("resource: %d rows match, more than the %d an export allows", e.Total, e.Limit)
}

// ExportAudited is ListAudited for a file export: every row matching q's search and filters, in q's order (q's paging
// is ignored), at most limit rows; more answer TooManyError rather than a cut list. The read and its audit row
// (action "<action>.export", meta plus "rows", the row count) commit together. meta follows the ListAudited rule.
func (s Store[T, I]) ExportAudited(ctx context.Context, actor audit.Actor, meta map[string]any, q crud.ListQuery, limit int, extra ...Cond) ([]T, error) {
	q.Page, q.Size = 1, limit
	var items []T
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		page, err := s.listIn(ctx, tx, q, s.restricted(ctx, extra))
		if err != nil {
			return err
		}
		if page.Total > limit {
			return TooManyError{Limit: limit, Total: page.Total}
		}
		items = page.Items
		after := make(map[string]any, len(meta)+1)
		for k, v := range meta {
			after[k] = v
		}
		after["rows"] = len(items)
		return audit.Record(ctx, tx, actor, audit.Entry{Action: s.Spec.Action + ".export", ResourceType: s.Spec.ResourceType, After: after})
	})
	return items, err
}

func (s Store[T, I]) listIn(ctx context.Context, tx pgx.Tx, q crud.ListQuery, extra []Cond) (crud.Page[T], error) {
	page := crud.Page[T]{Items: []T{}, Page: q.Page, Size: q.Size}
	args := []any{}
	where := "deleted_at IS NULL"
	add := func(sql string, a ...any) {
		for _, v := range a {
			args = append(args, v)
			sql = strings.Replace(sql, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		where += " AND " + sql
	}
	if q.Search != "" && len(s.Spec.SearchColumns) > 0 {
		parts := make([]string, len(s.Spec.SearchColumns))
		for i, c := range s.Spec.SearchColumns {
			parts[i] = c + ` ILIKE $1 ESCAPE '\'`
		}
		// the same pattern is reused for every column, so bind it once
		args = append(args, crud.LikePattern(q.Search))
		where += " AND (" + strings.Join(parts, " OR ") + ")"
	}
	for _, c := range extra {
		add(c.SQL, c.Args...)
	}
	args = append(args, q.Size, q.Offset())

	// Table, columns and OrderBy come from the Spec and the sort allow-list, never from request text.
	sql := fmt.Sprintf(`SELECT %s, count(*) OVER() FROM %s WHERE %s ORDER BY %s, id LIMIT $%d OFFSET $%d`,
		s.Spec.Columns, s.Spec.Table, where, q.OrderBy, len(args)-1, len(args))
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := s.Spec.Scan(listScanner{rows, &page.Total})
		if err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

// Get returns one row.
func (s Store[T, I]) Get(ctx context.Context, id string) (T, error) {
	var out T
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		out, err = s.GetIn(ctx, tx, id)
		return err
	})
	return out, err
}

// View is Get for personal data: the read and its audit row (action "<action>.view", no snapshot of the record, so
// the trail does not copy personal data) commit together, and a failed audit write fails the read.
func (s Store[T, I]) View(ctx context.Context, actor audit.Actor, id string) (T, error) {
	var out T
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		if out, err = s.getRestricted(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: s.Spec.Action + ".view", ResourceType: s.Spec.ResourceType, ResourceID: id})
	})
	return out, err
}

func (s Store[T, I]) restricted(ctx context.Context, extra []Cond) []Cond {
	if s.Spec.Restrict == nil {
		return extra
	}
	if c, ok := s.Spec.Restrict(ctx); ok {
		return append(append([]Cond{}, extra...), c)
	}
	return extra
}

// getRestricted is GetIn with the caller's limit applied: a row outside it is reported as not found, so its existence
// is not revealed.
func (s Store[T, I]) getRestricted(ctx context.Context, tx pgx.Tx, id string) (T, error) {
	conds := s.restricted(ctx, nil)
	if len(conds) == 0 {
		return s.GetIn(ctx, tx, id)
	}
	args := []any{id}
	where := "id::text = $1 AND deleted_at IS NULL"
	for _, c := range conds {
		sql := c.SQL
		for _, v := range c.Args {
			args = append(args, v)
			sql = strings.Replace(sql, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		where += " AND " + sql
	}
	out, err := s.Spec.Scan(tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE %s`, s.Spec.Columns, s.Spec.Table, where), args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, err
}

// GetIn is Get inside a transaction the caller owns.
func (s Store[T, I]) GetIn(ctx context.Context, tx pgx.Tx, id string) (T, error) {
	out, err := s.Spec.Scan(tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE id::text = $1 AND deleted_at IS NULL`, s.Spec.Columns, s.Spec.Table), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, err
}

// FindIn returns the first live row matching a condition ("lower(code) = lower($1)"), and whether there was one. The
// condition is written by the resource's own package, never taken from request text.
func (s Store[T, I]) FindIn(ctx context.Context, tx pgx.Tx, where string, args ...any) (T, bool, error) {
	out, err := s.Spec.Scan(tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE deleted_at IS NULL AND (%s) LIMIT 1`, s.Spec.Columns, s.Spec.Table, where), args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	return out, err == nil, err
}

// Create validates, inserts and audits.
func (s Store[T, I]) Create(ctx context.Context, actor audit.Actor, in I) (T, error) {
	var zero T
	in, err := s.Spec.Normalise(in)
	if err != nil {
		return zero, err
	}
	var out T
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		out, err = s.createIn(ctx, tx, actor, in)
		return err
	})
	if err != nil {
		return zero, s.fieldError(err)
	}
	return out, nil
}

// CreateIn is Create inside a transaction the caller owns (used to apply many rows in one transaction).
func (s Store[T, I]) CreateIn(ctx context.Context, tx pgx.Tx, actor audit.Actor, in I) (T, error) {
	var zero T
	in, err := s.Spec.Normalise(in)
	if err != nil {
		return zero, err
	}
	out, err := s.createIn(ctx, tx, actor, in)
	if err != nil {
		return zero, s.fieldError(err)
	}
	return out, nil
}

func (s Store[T, I]) createIn(ctx context.Context, tx pgx.Tx, actor audit.Actor, in I) (T, error) {
	var out T
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return out, tenancy.ErrNoTenant
	}
	cols := append([]string{"tenant_id"}, s.Spec.WriteColumns...)
	cols = append(cols, "created_by", "updated_by")
	holders := make([]string, len(cols))
	for i := range cols {
		holders[i] = "$" + strconv.Itoa(i+1)
	}
	n := len(cols)
	holders[n-2], holders[n-1] = fmt.Sprintf("NULLIF($%d, '')::uuid", n-1), fmt.Sprintf("NULLIF($%d, '')::uuid", n-1)
	args := append([]any{t.ID}, s.Spec.Args(in)...)
	args = append(args, actor.UserID)

	if s.Spec.Check != nil {
		if err := s.Spec.Check(ctx, tx, "", in); err != nil {
			return out, err
		}
	}
	sql := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) RETURNING %s`, s.Spec.Table, strings.Join(cols, ", "), strings.Join(holders, ", "), s.Spec.Columns)
	out, err := s.Spec.Scan(tx.QueryRow(ctx, sql, args...))
	if err != nil {
		return out, err
	}
	if s.Spec.AfterWrite != nil {
		if err := s.Spec.AfterWrite(ctx, tx, actor, s.Spec.ID(out), in); err != nil {
			return out, err
		}
	}
	return out, audit.Record(ctx, tx, actor, audit.Entry{Action: s.Spec.Action + ".create", ResourceType: s.Spec.ResourceType, ResourceID: s.Spec.ID(out), After: s.auditView(out)})
}

// Update replaces every field and audits before and after.
func (s Store[T, I]) Update(ctx context.Context, actor audit.Actor, id string, in I) (T, error) {
	var zero T
	in, err := s.Spec.Normalise(in)
	if err != nil {
		return zero, err
	}
	var after T
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		after, err = s.updateIn(ctx, tx, actor, id, in)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return zero, ErrNotFound
	}
	if err != nil {
		return zero, s.fieldError(err)
	}
	return after, nil
}

// UpdateIn is Update inside a transaction the caller owns.
func (s Store[T, I]) UpdateIn(ctx context.Context, tx pgx.Tx, actor audit.Actor, id string, in I) (T, error) {
	var zero T
	in, err := s.Spec.Normalise(in)
	if err != nil {
		return zero, err
	}
	after, err := s.updateIn(ctx, tx, actor, id, in)
	if errors.Is(err, pgx.ErrNoRows) {
		return zero, ErrNotFound
	}
	if err != nil {
		return zero, s.fieldError(err)
	}
	return after, nil
}

func (s Store[T, I]) updateIn(ctx context.Context, tx pgx.Tx, actor audit.Actor, id string, in I) (T, error) {
	var after T
	sets := make([]string, len(s.Spec.WriteColumns))
	for i, c := range s.Spec.WriteColumns {
		sets[i] = fmt.Sprintf("%s = $%d", c, i+2)
	}
	by := len(s.Spec.WriteColumns) + 2
	sets = append(sets, fmt.Sprintf("updated_by = NULLIF($%d, '')::uuid", by))
	args := append([]any{id}, s.Spec.Args(in)...)
	args = append(args, actor.UserID)

	before, err := s.Spec.Scan(tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, s.Spec.Columns, s.Spec.Table), id))
	if err != nil {
		return after, err
	}
	if s.Spec.Check != nil {
		if err := s.Spec.Check(ctx, tx, id, in); err != nil {
			return after, err
		}
	}
	sql := fmt.Sprintf(`UPDATE %s SET %s WHERE id = $1::uuid RETURNING %s`, s.Spec.Table, strings.Join(sets, ", "), s.Spec.Columns)
	if after, err = s.Spec.Scan(tx.QueryRow(ctx, sql, args...)); err != nil {
		return after, err
	}
	if s.Spec.AfterWrite != nil {
		if err := s.Spec.AfterWrite(ctx, tx, actor, id, in); err != nil {
			return after, err
		}
	}
	return after, audit.Record(ctx, tx, actor, audit.Entry{Action: s.Spec.Action + ".update", ResourceType: s.Spec.ResourceType, ResourceID: id, Before: s.auditView(before), After: s.auditView(after)})
}

// Delete soft-deletes a row, which frees its unique code.
func (s Store[T, I]) Delete(ctx context.Context, actor audit.Actor, id string) error {
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		return s.deleteIn(ctx, tx, actor, id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return s.fieldError(err)
}

// DeleteIn is Delete inside a transaction the caller owns.
func (s Store[T, I]) DeleteIn(ctx context.Context, tx pgx.Tx, actor audit.Actor, id string) error {
	err := s.deleteIn(ctx, tx, actor, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return s.fieldError(err)
}

func (s Store[T, I]) deleteIn(ctx context.Context, tx pgx.Tx, actor audit.Actor, id string) error {
	before, err := s.Spec.Scan(tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, s.Spec.Columns, s.Spec.Table), id))
	if err != nil {
		return err
	}
	if s.Spec.BeforeDelete != nil {
		if err := s.Spec.BeforeDelete(ctx, tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET deleted_at = now(), updated_by = NULLIF($2, '')::uuid WHERE id = $1::uuid`, s.Spec.Table), id, actor.UserID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, actor, audit.Entry{Action: s.Spec.Action + ".delete", ResourceType: s.Spec.ResourceType, ResourceID: id, Before: s.auditView(before)})
}
