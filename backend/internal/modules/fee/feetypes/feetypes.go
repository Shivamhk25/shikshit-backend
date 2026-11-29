// Package feetypes implements FEE-09 Fee Types: one charge (Tuition fee, Bus fee) with how often it is billed, who it
// applies to and whether it can be refunded.
package feetypes

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feelinks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the fee type does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Frequencies are how often a fee type can be billed.
var Frequencies = []string{"once", "monthly", "quarterly", "half_yearly", "annually"}

// Applicabilities are who a fee type is billed to.
var Applicabilities = []string{"all", "new_students", "existing_students", "optional"}

// FeeType is a fee type as the API shows it.
type FeeType struct {
	ID            string    `json:"id"`
	Code          string    `json:"code"`
	Name          string    `json:"name"`
	CategoryID    string    `json:"categoryId"`
	CategoryName  string    `json:"categoryName"`
	Frequency     string    `json:"frequency"`
	Applicability string    `json:"applicability"`
	IsRefundable  bool      `json:"isRefundable"`
	Description   *string   `json:"description"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name, CategoryID, Frequency, Applicability string
	IsRefundable                                     bool
	Description                                      *string
	Status                                           string
}

// Filter narrows a list.
type Filter struct{ CategoryID, Frequency, Applicability, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "categoryName": "category_name", "frequency": "frequency", "createdAt": "created_at"}

// DefaultSort lists by name.
const DefaultSort = "name"

const columns = `id::text, code, name, category_id::text,
	(SELECT c.name FROM fee_categories c WHERE c.tenant_id = fee_types.tenant_id AND c.id = fee_types.category_id) AS category_name,
	frequency, applicability, is_refundable, description, status, created_at, updated_at`

func scan(r resource.Scanner) (FeeType, error) {
	var f FeeType
	err := r.Scan(&f.ID, &f.Code, &f.Name, &f.CategoryID, &f.CategoryName, &f.Frequency, &f.Applicability, &f.IsRefundable, &f.Description, &f.Status, &f.CreatedAt, &f.UpdatedAt)
	return f, err
}

// Normalise trims, defaults and validates one fee type on its own; the category is checked in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name, in.CategoryID = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name), strings.TrimSpace(in.CategoryID)
	in.Description = crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	if in.CategoryID == "" {
		errs.Add("categoryId", "required", "Choose a fee category.")
	}
	errs.Choice("frequency", in.Frequency, Frequencies...)
	errs.Choice("applicability", in.Applicability, Applicabilities...)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[FeeType, Input]{
	Table: "fee_types", Action: "fee_types", ResourceType: "fee_type",
	Columns: columns, Scan: scan, ID: func(f FeeType) string { return f.ID },
	WriteColumns: []string{"code", "name", "category_id", "frequency", "applicability", "is_refundable", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.CategoryID, in.Frequency, in.Applicability, in.IsRefundable, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// the category must exist and be active (an inactive one keeps the types it has, but takes no new ones)
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM fee_categories WHERE id::text = $1 AND deleted_at IS NULL`, in.CategoryID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "categoryId", Code: "not_found", Message: "This fee category does not exist."}}
		}
		if err != nil {
			return err
		}
		if status != "active" {
			var same int
			if id != "" {
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM fee_types WHERE id::text = $1 AND category_id::text = $2`, id, in.CategoryID).Scan(&same); err != nil {
					return err
				}
			}
			if same == 0 {
				return crud.FieldErrors{{Field: "categoryId", Code: "inactive", Message: "This fee category is inactive. Choose an active one."}}
			}
		}
		return nil
	},
	// a fee type still billed by a schedule or a late fee rule cannot be deleted; make it inactive instead
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		used, err := feelinks.InUse(ctx, tx, id)
		if err != nil || !used {
			return err
		}
		return resource.InUseError{Message: "A fee schedule, a late fee rule or a class fee structure still uses this fee type. Remove it there or make the fee type inactive."}
	},
	Constraints: map[string]crud.FieldError{
		"fee_types_tenant_code_uq":             {Field: "code", Code: "duplicate", Message: "Another fee type already uses this code."},
		"fee_types_tenant_id_category_id_fkey": {Field: "categoryId", Code: "not_found", Message: "This fee category does not exist."},
	},
}

// Service reads and writes fee types.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[FeeType, Input] {
	return resource.Store[FeeType, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of fee types.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[FeeType], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"category_id::text", f.CategoryID}, {"frequency", f.Frequency}, {"applicability", f.Applicability}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one fee type.
func (s Service) Get(ctx context.Context, id string) (FeeType, error) { return s.store().Get(ctx, id) }

// Create adds a fee type.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (FeeType, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a fee type's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (FeeType, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a fee type.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
