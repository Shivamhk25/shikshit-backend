// Package roletemplates implements SAD-10: the library of default roles copied into every new institute
// (provision_tenant_roles), managed by the platform team from the console.
//
// Rules enforced here (each has a test):
//   - the code is chosen once and never changes; the Admin template (is_admin) cannot be deleted, deactivated or
//     have its grants changed, and no other template can be made an admin template;
//   - every grant is a permission code, or a wildcard pattern, that matches something in the permission catalog,
//     with one of the known scopes; a grant appears once per template;
//   - a template that institutes have copied cannot be deleted (409 in_use); deactivate it instead;
//   - changes reach only institutes created afterwards. Roles already copied are never touched;
//   - every create, change and delete is audited.
package roletemplates

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

var (
	// ErrNotFound is returned for an unknown template code.
	ErrNotFound = errors.New("roletemplates: not found")
	// ErrAdminTemplate is returned when a change would break the Admin template.
	ErrAdminTemplate = errors.New("The Admin template cannot be deleted, deactivated or have its permissions changed.")
	// ErrInUse is returned when institutes still hold roles copied from the template.
	ErrInUse = errors.New("Institutes use this template. Deactivate it instead of deleting it.")
)

// Scopes a grant may carry (the role_template_permissions check constraint).
var Scopes = []string{"tenant", "campus", "department", "class_section", "assigned_route", "assigned_hostel", "own_children", "self", "owned"}

var (
	codeRe    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	patternRe = regexp.MustCompile(`^(\*|[a-z][a-z0-9_]*)\.(\*|[a-z][a-z0-9_]*)\.(\*|[a-z][a-z0-9_]*)$`)
)

// Grant is one permission (or wildcard pattern) with its scope.
type Grant struct {
	Permission string `json:"permission"`
	Scope      string `json:"scope"`
}

// Template is a role template as the console shows it.
type Template struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	IsAdmin     bool    `json:"isAdmin"`
	IsActive    bool    `json:"isActive"`
	SortOrder   int     `json:"sortOrder"`
	Grants      []Grant `json:"grants"`
	// InstituteRoles counts live roles in institutes that were copied from this template.
	InstituteRoles int `json:"instituteRoles"`
}

// Input is what a create or replace carries.
type Input struct {
	Code        string
	Name        string
	Description *string
	IsActive    bool
	SortOrder   int
	Grants      []Grant
}

// Service manages role templates.
type Service struct{ DB tenancy.Beginner }

func (s Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return tenancy.WithTx(ctx, s.DB, "", tenancy.TierPlatform, fn)
}

const selectSQL = `SELECT t.code, t.name, t.description, t.is_admin, t.is_active, t.sort_order,
	COALESCE((SELECT u.live FROM role_template_use() u WHERE u.template_code = t.code), 0)
	FROM role_templates t`

func scan(r interface{ Scan(...any) error }, t *Template) error {
	return r.Scan(&t.Code, &t.Name, &t.Description, &t.IsAdmin, &t.IsActive, &t.SortOrder, &t.InstituteRoles)
}

func grantsOf(ctx context.Context, tx pgx.Tx, code string) ([]Grant, error) {
	rows, err := tx.Query(ctx, `SELECT permission_code, scope FROM role_template_permissions WHERE template_code = $1 ORDER BY permission_code`, code)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.Permission, &g.Scope); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func get(ctx context.Context, tx pgx.Tx, code string, lock bool) (Template, error) {
	var t Template
	q := selectSQL + ` WHERE t.code = $1`
	if lock {
		q += ` FOR UPDATE OF t`
	}
	if err := scan(tx.QueryRow(ctx, q, code), &t); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return t, ErrNotFound
		}
		return t, err
	}
	var err error
	t.Grants, err = grantsOf(ctx, tx, code)
	return t, err
}

// List returns every template (including inactive ones) in display order, with its grants.
func (s Service) List(ctx context.Context) ([]Template, error) {
	out := []Template{}
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectSQL+` ORDER BY t.sort_order, t.code`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t Template
			if err := scan(rows, &t); err != nil {
				rows.Close()
				return err
			}
			out = append(out, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if out[i].Grants, err = grantsOf(ctx, tx, out[i].Code); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Get returns one template.
func (s Service) Get(ctx context.Context, code string) (Template, error) {
	var t Template
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		t, err = get(ctx, tx, code, false)
		return err
	})
	return t, err
}

// matches reports whether a grant pattern matches a catalog code, segment by segment ("*" matches any segment).
func matches(pattern, code string) bool {
	p, c := strings.Split(pattern, "."), strings.Split(code, ".")
	if len(p) != len(c) {
		return false
	}
	for i := range p {
		if p[i] != "*" && p[i] != c[i] {
			return false
		}
	}
	return true
}

// validate checks the fields and the grants against the permission catalog.
func validate(ctx context.Context, tx pgx.Tx, in *Input, creating bool) error {
	var errs crud.FieldErrors
	in.Code, in.Name = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name)
	if creating && (!codeRe.MatchString(in.Code) || len(in.Code) > 40) {
		errs.Add("code", "invalid_code", "Use lowercase letters, digits and underscores, starting with a letter (at most 40).")
	}
	errs.Required("name", "a name", in.Name, 100)
	errs.Optional("description", "the description", in.Description, 500)
	if in.SortOrder < 0 || in.SortOrder > 10000 {
		errs.Add("sortOrder", "out_of_range", "Sort order must be between 0 and 10000.")
	}
	if len(in.Grants) > 500 {
		errs.Add("grants", "too_many", "A template can have at most 500 grants.")
		return errs.OrNil()
	}
	var catalog []string
	if len(in.Grants) > 0 {
		rows, err := tx.Query(ctx, `SELECT code FROM permissions`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return err
			}
			catalog = append(catalog, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, g := range in.Grants {
		switch {
		case !patternRe.MatchString(g.Permission):
			errs.Add("grants", "invalid_permission", g.Permission+" is not a permission code (module.resource.action, * allowed).")
			continue
		case seen[g.Permission]:
			errs.Add("grants", "duplicate", g.Permission+" is listed twice.")
			continue
		}
		seen[g.Permission] = true
		known := false
		for _, c := range catalog {
			if matches(g.Permission, c) {
				known = true
				break
			}
		}
		if !known {
			errs.Add("grants", "unknown_permission", g.Permission+" matches nothing in the permission catalog.")
		}
		ok := false
		for _, sc := range Scopes {
			ok = ok || sc == g.Scope
		}
		if !ok {
			errs.Add("grants", "invalid_scope", g.Scope+" is not a known scope.")
		}
	}
	return errs.OrNil()
}

func writeGrants(ctx context.Context, tx pgx.Tx, code string, grants []Grant) error {
	if _, err := tx.Exec(ctx, `DELETE FROM role_template_permissions WHERE template_code = $1`, code); err != nil {
		return err
	}
	for _, g := range grants {
		if _, err := tx.Exec(ctx, `INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES ($1, $2, $3)`, code, g.Permission, g.Scope); err != nil {
			return err
		}
	}
	return nil
}

// Create adds a template.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Template, error) {
	var out Template
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := validate(ctx, tx, &in, true); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO role_templates (code, name, description, is_admin, is_active, sort_order) VALUES ($1, $2, $3, false, $4, $5)`,
			in.Code, in.Name, in.Description, in.IsActive, in.SortOrder); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return crud.FieldErrors{{Field: "code", Code: "duplicate", Message: "Another template already uses this code."}}
			}
			return err
		}
		if err := writeGrants(ctx, tx, in.Code, in.Grants); err != nil {
			return err
		}
		var err error
		if out, err = get(ctx, tx, in.Code, false); err != nil {
			return err
		}
		return audit.RecordPlatform(ctx, tx, a, "", audit.Entry{Action: "role_templates.create", ResourceType: "role_template", ResourceID: in.Code, After: out})
	})
	return out, err
}

// Replace changes a template's details and grants. The code in in.Code is ignored.
func (s Service) Replace(ctx context.Context, a audit.Actor, code string, in Input) (Template, error) {
	var out Template
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		before, err := get(ctx, tx, code, true)
		if err != nil {
			return err
		}
		in.Code = code
		if err := validate(ctx, tx, &in, false); err != nil {
			return err
		}
		if before.IsAdmin && (!in.IsActive || !sameGrants(before.Grants, in.Grants)) {
			return ErrAdminTemplate
		}
		if _, err := tx.Exec(ctx, `UPDATE role_templates SET name = $2, description = $3, is_active = $4, sort_order = $5 WHERE code = $1`,
			code, in.Name, in.Description, in.IsActive, in.SortOrder); err != nil {
			return err
		}
		if err := writeGrants(ctx, tx, code, in.Grants); err != nil {
			return err
		}
		if out, err = get(ctx, tx, code, false); err != nil {
			return err
		}
		return audit.RecordPlatform(ctx, tx, a, "", audit.Entry{Action: "role_templates.update", ResourceType: "role_template", ResourceID: code, Before: before, After: out})
	})
	return out, err
}

func sameGrants(a, b []Grant) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[Grant]bool{}
	for _, g := range a {
		m[g] = true
	}
	for _, g := range b {
		if !m[g] {
			return false
		}
	}
	return true
}

// Delete removes a template nobody has copied.
func (s Service) Delete(ctx context.Context, a audit.Actor, code string) error {
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		before, err := get(ctx, tx, code, true)
		if err != nil {
			return err
		}
		if before.IsAdmin {
			return ErrAdminTemplate
		}
		// Counts every role, soft-deleted ones included: they still point at the template. (Institute roles are
		// row-level secured, so the platform tier reads the count through role_template_use().)
		var n int
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT total FROM role_template_use() WHERE template_code = $1), 0)`, code).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrInUse
		}
		if _, err := tx.Exec(ctx, `DELETE FROM role_templates WHERE code = $1`, code); err != nil {
			return err
		}
		return audit.RecordPlatform(ctx, tx, a, "", audit.Entry{Action: "role_templates.delete", ResourceType: "role_template", ResourceID: code, Before: before})
	})
}
