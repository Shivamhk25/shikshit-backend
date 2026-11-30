// Package feecategories implements FEE-10 Fee Category: groups of fee types, such as Tuition or Transport.
package feecategories

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the category does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Category is a fee category as the API shows it.
type Category struct {
	ID          string    `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name  string
	Description *string
	Status      string
}

// Filter narrows a list.
type Filter struct{ Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "createdAt": "created_at"}

// DefaultSort lists by name.
const DefaultSort = "name"

func scan(r resource.Scanner) (Category, error) {
	var c Category
	err := r.Scan(&c.ID, &c.Code, &c.Name, &c.Description, &c.Status, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name, in.Description = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Category, Input]{
	Table: "fee_categories", Action: "fee_categories", ResourceType: "fee_category",
	Columns: `id::text, code, name, description, status, created_at, updated_at`, Scan: scan, ID: func(c Category) string { return c.ID },
	WriteColumns:  []string{"code", "name", "description", "status"},
	Args:          func(in Input) []any { return []any{in.Code, in.Name, in.Description, in.Status} },
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// a category still used by a live fee type cannot be deleted; make it inactive instead
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM fee_types WHERE category_id::text = $1 AND deleted_at IS NULL`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return resource.InUseError{Message: "Fee types still use this category. Move them or make the category inactive."}
		}
		return nil
	},
	Constraints: map[string]crud.FieldError{
		"fee_categories_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another category already uses this code."},
	},
}

// Service reads and writes fee categories.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Category, Input] {
	return resource.Store[Category, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of categories.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Category], error) {
	var conds []resource.Cond
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one category.
func (s Service) Get(ctx context.Context, id string) (Category, error) { return s.store().Get(ctx, id) }

// Create adds a category.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Category, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a category's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Category, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a category that no fee type uses.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
