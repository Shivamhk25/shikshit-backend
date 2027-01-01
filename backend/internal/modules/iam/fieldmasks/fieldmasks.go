// Package fieldmasks implements IAM-07 field-level visibility: which roles may see the sensitive fields in
// authz.FieldCatalog. The settings belong to a role; a change reaches its holders on their next request (a trigger
// bumps their access version).
package fieldmasks

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the role does not exist in this institute.
var ErrNotFound = errors.New("fieldmasks: role not found")

// Item is one maskable field as it applies to one role.
type Item struct {
	Resource       string `json:"resource"`
	Field          string `json:"field"`
	Label          string `json:"label"`
	DefaultVisible bool   `json:"defaultVisible"`
	Visible        bool   `json:"visible"`
	Overridden     bool   `json:"overridden"`
}

// Setting is what Replace accepts for one field.
type Setting struct {
	Resource, Field string
	Visible         bool
}

// Service reads and writes the settings.
type Service struct{ DB tenancy.Beginner }

func load(ctx context.Context, tx pgx.Tx, roleID string) ([]Item, error) {
	if _, err := uuid.Parse(roleID); err != nil {
		return nil, ErrNotFound
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM roles WHERE id = $1::uuid AND deleted_at IS NULL)`, roleID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	over := authz.RoleMasks{}
	rows, err := tx.Query(ctx, `SELECT resource, field, visible FROM role_field_masks WHERE role_id = $1::uuid`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var res, field string
		var v bool
		if err := rows.Scan(&res, &field, &v); err != nil {
			return nil, err
		}
		over[authz.FieldKey(res, field)] = v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(authz.FieldCatalog))
	for _, f := range authz.FieldCatalog {
		v, set := over[authz.FieldKey(f.Resource, f.Field)]
		if !set {
			v = f.DefaultVisible
		}
		out = append(out, Item{Resource: f.Resource, Field: f.Field, Label: f.Label, DefaultVisible: f.DefaultVisible, Visible: v, Overridden: set})
	}
	return out, nil
}

// List returns every maskable field with the role's setting.
func (s Service) List(ctx context.Context, roleID string) ([]Item, error) {
	var out []Item
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		out, err = load(ctx, tx, roleID)
		return err
	})
	return out, err
}

// Replace sets the role's visibility for the given fields and clears every other override, so the role ends up with
// exactly the settings sent. Unknown or repeated fields are refused. The permission iam.field_masks.manage is the
// gate: only Admin holds it by default, and every change is audited. System roles can be changed: the Admin role cannot otherwise be given fields that are hidden by
// default, and this changes visibility, not grants.
func (s Service) Replace(ctx context.Context, a audit.Actor, roleID string, in []Setting) ([]Item, error) {
	var errs crud.FieldErrors
	seen := map[string]bool{}
	for i, x := range in {
		k := authz.FieldKey(x.Resource, x.Field)
		name := fmt.Sprintf("items[%d]", i)
		if _, ok := authz.FindField(x.Resource, x.Field); !ok {
			errs.Add(name, "unknown_field", "This field cannot be masked.")
		} else if seen[k] {
			errs.Add(name, "duplicate", "This field is listed twice.")
		}
		seen[k] = true
	}
	if err := errs.OrNil(); err != nil {
		return nil, err
	}
	var out []Item
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		t, _ := tenancy.FromContext(ctx)
		before, err := load(ctx, tx, roleID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM role_field_masks WHERE role_id = $1::uuid`, roleID); err != nil {
			return err
		}
		for _, x := range in {
			if _, err := tx.Exec(ctx, `INSERT INTO role_field_masks (tenant_id, role_id, resource, field, visible) VALUES ($1, $2::uuid, $3, $4, $5)`,
				t.ID, roleID, x.Resource, x.Field, x.Visible); err != nil {
				return err
			}
		}
		if out, err = load(ctx, tx, roleID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "field_masks.replace", ResourceType: "role", ResourceID: roleID, Before: before, After: out})
	})
	return out, err
}
