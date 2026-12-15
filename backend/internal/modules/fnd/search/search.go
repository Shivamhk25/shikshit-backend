// Package search implements FND-22: one query over the record types a palette offers (students, guardians, classes,
// staff). It is not an index. Each type is a plain indexed query run inside one tenant-bound transaction, narrowed by
// the same data scope as that type's list endpoint, and it matches names and codes only: never phone numbers, email
// addresses or government ids. Reads of personal records go to the data access log without the text typed.
package search

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Type names a kind of result.
type Type string

// The searchable record types, in the order groups are returned. Screen is searched by the handler (the caller's
// own menu), not here.
const (
	Screen   Type = "screen"
	Student  Type = "student"
	Guardian Type = "guardian"
	Class    Type = "class"
	Staff    Type = "staff"
)

// Limits.
const (
	MinQuery     = 2
	MaxQuery     = 100
	DefaultLimit = 5
	MaxLimit     = 10
)

// Source is one type the caller may search. Ctx carries the caller's data scope for that type (scope.WithClassSections
// for a teacher), set the way the type's list endpoint sets it.
type Source struct {
	Type Type
	Ctx  context.Context
}

// Hit is one result. Subtitle is empty when there is nothing to add.
type Hit struct{ ID, Title, Subtitle string }

// Group is the hits of one type.
type Group struct {
	Type Type
	Hits []Hit
}

// Service runs searches.
type Service struct{ DB tenancy.Beginner }

// Validate trims q and checks its length.
func Validate(q string) (string, error) {
	q = strings.TrimSpace(q)
	if n := len([]rune(q)); n < MinQuery || n > MaxQuery {
		var fe crud.FieldErrors
		fe.Add("q", "invalid", "Type 2 to 100 characters.")
		return "", fe
	}
	return q, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// Name expressions. No trigram index backs them: the runtime role reads under row-level security, and LIKE and lower() are
// not leakproof, so the planner may not use an index on them (checked in search_test.go). The tenant_id index narrows the
// scan to one institute's rows instead.
const (
	studentName  = `lower(students.first_name || ' ' || COALESCE(students.middle_name || ' ', '') || COALESCE(students.last_name, ''))`
	studentCode  = `lower(students.registration_code)`
	guardianName = `lower(guardians.name)`
)

type query struct {
	sql    string // uses $1 (contains pattern), $2 (starts-with pattern), $3 (limit); a scope condition is appended as $4
	scope  func(context.Context) (resource.Cond, bool)
	audit  string   // resource type written to the data access log; "" for no personal data
	fields []string // what the hit shows, for the log
}

var queries = map[Type]query{
	Student: {
		sql: `SELECT students.id::text, btrim(students.first_name || ' ' || COALESCE(students.middle_name || ' ', '') || COALESCE(students.last_name, '')),
				students.registration_code || COALESCE(' · ' || cur.class_name || ' ' || cur.section_name, '')
			FROM students LEFT JOIN LATERAL (SELECT c.name AS class_name, sec.name AS section_name FROM student_enrollments e
				JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id AND y.is_current AND y.deleted_at IS NULL
				JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
				JOIN sections sec ON sec.tenant_id = e.tenant_id AND sec.id = e.section_id
				WHERE e.tenant_id = students.tenant_id AND e.student_id = students.id AND e.deleted_at IS NULL AND e.status = 'enrolled' LIMIT 1) cur ON true
			WHERE students.deleted_at IS NULL AND (` + studentCode + ` LIKE $1 OR ` + studentName + ` LIKE $1) %s
			ORDER BY (` + studentCode + ` LIKE $2 OR ` + studentName + ` LIKE $2) DESC, ` + studentName + `, students.id LIMIT $3`,
		scope: stuscope.Student("students", "id"), audit: "student", fields: []string{"name", "registration_code", "class"},
	},
	Guardian: {
		sql: `SELECT guardians.id::text, guardians.name, '' FROM guardians
			WHERE guardians.deleted_at IS NULL AND ` + guardianName + ` LIKE $1 %s
			ORDER BY (` + guardianName + ` LIKE $2) DESC, ` + guardianName + `, guardians.id LIMIT $3`,
		scope: stuscope.Guardian, audit: "guardian", fields: []string{"name"},
	},
	Class: {
		sql: `SELECT classes.id::text, classes.name, classes.code FROM classes
			WHERE classes.deleted_at IS NULL AND (lower(classes.name) LIKE $1 OR lower(classes.code) LIKE $1) %s
			ORDER BY (lower(classes.name) LIKE $2) DESC, classes.display_order, classes.name, classes.id LIMIT $3`,
	},
	Staff: {
		sql: `SELECT users.id::text, users.display_name, '' FROM users
			WHERE users.deleted_at IS NULL AND users.person_type IS DISTINCT FROM 'student' AND users.person_type IS DISTINCT FROM 'guardian'
			  AND lower(users.display_name) LIKE $1 %s
			ORDER BY (lower(users.display_name) LIKE $2) DESC, lower(users.display_name), users.id LIMIT $3`,
		audit: "user", fields: []string{"name"},
	},
}

// Search runs q against each allowed type in one transaction and returns the groups that have hits. q must already be
// validated; limit is clamped to 1..MaxLimit. Hits of personal records are logged in the same transaction.
func (s Service) Search(ctx context.Context, a audit.Actor, q string, limit int, allowed []Source) ([]Group, error) {
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	like := escapeLike(strings.ToLower(q))
	var out []Group
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		for _, src := range allowed {
			qr, ok := queries[src.Type]
			if !ok {
				continue
			}
			extra, args := "", []any{"%" + like + "%", like + "%", limit}
			if qr.scope != nil {
				if c, narrowed := qr.scope(src.Ctx); narrowed {
					extra, args = " AND "+strings.Replace(c.SQL, "?", "$4", 1), append(args, c.Args...)
				}
			}
			rows, err := tx.Query(ctx, strings.Replace(qr.sql, "%s", extra, 1), args...)
			if err != nil {
				return err
			}
			g := Group{Type: src.Type}
			for rows.Next() {
				var h Hit
				if err := rows.Scan(&h.ID, &h.Title, &h.Subtitle); err != nil {
					rows.Close()
					return err
				}
				g.Hits = append(g.Hits, h)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if len(g.Hits) == 0 {
				continue
			}
			if qr.audit != "" {
				if err := logReads(ctx, tx, a, qr.audit, qr.fields, g.Hits); err != nil {
					return err
				}
			}
			out = append(out, g)
		}
		return nil
	})
	return out, err
}

// logReads writes one data access log row per record shown, in one statement. The row names the record and the fields
// shown, never the text typed.
func logReads(ctx context.Context, tx pgx.Tx, a audit.Actor, resourceType string, fields []string, hits []Hit) error {
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return tenancy.ErrNoTenant
	}
	_, err := tx.Exec(ctx, `INSERT INTO data_access_log (tenant_id, user_id, resource_type, resource_id, fields, purpose, request_id)
		SELECT $1, $2::uuid, $3, id, $4, 'search', NULLIF($5, '') FROM unnest($6::text[]) AS id`,
		t.ID, a.UserID, resourceType, fields, a.RequestID, ids)
	return err
}
