// Package concessiontypes implements FEE-08 Concession Types: kinds of fee reduction (sibling, staff ward, RTE), a fixed
// amount in paise or a percentage in basis points.
package concessiontypes

import (
	"context"
	"strings"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the concession type does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxPaise is the largest fixed amount accepted (₹1 crore).
const MaxPaise = 1_000_000_000

// MaxBasisPoints is 100%.
const MaxBasisPoints = 10_000

// ConcessionType is a concession type as the API shows it.
type ConcessionType struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	Name         string    `json:"name"`
	ValueType    string    `json:"valueType"`
	DefaultValue int       `json:"defaultValue"`
	Currency     string    `json:"currency"`
	RteOnly      bool      `json:"rteOnly"`
	Description  *string   `json:"description"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name, ValueType string
	DefaultValue          int
	RteOnly               bool
	Description           *string
	Status                string
}

// Filter narrows a list.
type Filter struct{ ValueType, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "valueType": "value_type", "createdAt": "created_at"}

// DefaultSort lists by name.
const DefaultSort = "name"

func scan(r resource.Scanner) (ConcessionType, error) {
	var c ConcessionType
	err := r.Scan(&c.ID, &c.Code, &c.Name, &c.ValueType, &c.DefaultValue, &c.RteOnly, &c.Description, &c.Status, &c.CreatedAt, &c.UpdatedAt)
	c.Currency = "INR"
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
	errs.Choice("valueType", in.ValueType, "fixed", "percentage")
	switch {
	case in.DefaultValue < 0:
		errs.Add("defaultValue", "out_of_range", "The value cannot be negative.")
	case in.ValueType == "percentage" && in.DefaultValue > MaxBasisPoints:
		errs.Add("defaultValue", "out_of_range", "A percentage cannot be more than 100% (10000 basis points).")
	case in.ValueType == "fixed" && in.DefaultValue > MaxPaise:
		errs.Add("defaultValue", "out_of_range", "The amount is too large.")
	}
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[ConcessionType, Input]{
	Table: "concession_types", Action: "concession_types", ResourceType: "concession_type",
	Columns: `id::text, code, name, value_type, default_value, rte_only, description, status, created_at, updated_at`,
	Scan:    scan, ID: func(c ConcessionType) string { return c.ID },
	WriteColumns: []string{"code", "name", "value_type", "default_value", "rte_only", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.ValueType, in.DefaultValue, in.RteOnly, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"concession_types_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another concession type already uses this code."},
		"concession_types_percent_ck":     {Field: "defaultValue", Code: "out_of_range", Message: "A percentage cannot be more than 100%."},
	},
}

// Service reads and writes concession types.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[ConcessionType, Input] {
	return resource.Store[ConcessionType, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of concession types.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[ConcessionType], error) {
	var conds []resource.Cond
	if f.ValueType != "" {
		conds = append(conds, resource.Cond{SQL: "value_type = ?", Args: []any{f.ValueType}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one concession type.
func (s Service) Get(ctx context.Context, id string) (ConcessionType, error) {
	return s.store().Get(ctx, id)
}

// Create adds a concession type.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (ConcessionType, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a concession type's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (ConcessionType, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a concession type.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
