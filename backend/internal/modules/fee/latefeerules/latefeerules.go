// Package latefeerules implements FEE-14 Late Fee Rules: a late fee added when a due is still unpaid some days after
// its due date, a fixed amount (paise) or a percentage (basis points) of the due, optionally capped.
package latefeerules

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feelinks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the rule does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

var link = feelinks.Link{Table: "late_fee_rule_fee_types", OwnerCol: "rule_id", OwnerTable: "late_fee_rules"}

// MaxPaise is the largest amount accepted (₹1 crore).
const MaxPaise = 1_000_000_000

// Rule is a late fee rule as the API shows it.
type Rule struct {
	ID           string             `json:"id"`
	Code         string             `json:"code"`
	DaysAfterDue int                `json:"daysAfterDue"`
	ValueType    string             `json:"valueType"`
	Value        int                `json:"value"`
	MaxCap       *int               `json:"maxCap"`
	Currency     string             `json:"currency"`
	Description  *string            `json:"description"`
	FeeTypes     []feelinks.FeeType `json:"feeTypes"`
	Status       string             `json:"status"`
	CreatedAt    time.Time          `json:"createdAt"`
	UpdatedAt    time.Time          `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, ValueType string
	DaysAfterDue    int
	Value           int
	MaxCap          *int
	Description     *string
	FeeTypeIDs      []string
	Status          string
}

// Filter narrows a list.
type Filter struct{ ValueType, FeeTypeID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "daysAfterDue": "days_after_due", "createdAt": "created_at"}

// DefaultSort lists by how late they start.
const DefaultSort = "daysAfterDue"

var columns = `id::text, code, days_after_due, value_type, value, max_cap, description, ` + link.Column() + `, status, created_at, updated_at`

func scan(r resource.Scanner) (Rule, error) {
	var x Rule
	var types []byte
	if err := r.Scan(&x.ID, &x.Code, &x.DaysAfterDue, &x.ValueType, &x.Value, &x.MaxCap, &x.Description, &types, &x.Status, &x.CreatedAt, &x.UpdatedAt); err != nil {
		return x, err
	}
	x.Currency = "INR"
	var err error
	x.FeeTypes, err = feelinks.Decode(types)
	return x, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Description = strings.TrimSpace(in.Code), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Range("daysAfterDue", "days after the due date", in.DaysAfterDue, 1, 365)
	errs.Choice("valueType", in.ValueType, "fixed", "percentage")
	switch {
	case in.Value <= 0:
		errs.Add("value", "out_of_range", "The value must be more than zero.")
	case in.ValueType == "percentage" && in.Value > 10000:
		errs.Add("value", "out_of_range", "A percentage cannot be more than 100% (10000 basis points).")
	case in.Value > MaxPaise:
		errs.Add("value", "out_of_range", "The amount is too large.")
	}
	if in.MaxCap != nil {
		switch {
		case *in.MaxCap <= 0 || *in.MaxCap > MaxPaise:
			errs.Add("maxCap", "out_of_range", "The cap must be a positive amount.")
		case in.ValueType == "fixed" && *in.MaxCap < in.Value:
			errs.Add("maxCap", "below_value", "The cap cannot be less than the fixed late fee.")
		}
	}
	errs.Optional("description", "description", in.Description, 500)
	in.FeeTypeIDs = feelinks.Clean(&errs, in.FeeTypeIDs)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Rule, Input]{
	Table: "late_fee_rules", Action: "late_fee_rules", ResourceType: "late_fee_rule",
	Columns: columns, Scan: scan, ID: func(x Rule) string { return x.ID },
	WriteColumns: []string{"code", "days_after_due", "value_type", "value", "max_cap", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.DaysAfterDue, in.ValueType, in.Value, in.MaxCap, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "description"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		return link.Check(ctx, tx, id, in.FeeTypeIDs)
	},
	// the fee types are saved with the record and audited on their own row (the record's snapshot is taken before)
	AfterWrite: func(ctx context.Context, tx pgx.Tx, a audit.Actor, id string, in Input) error {
		if err := link.Replace(ctx, tx, id, in.FeeTypeIDs); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "late_fee_rules.fee_types", ResourceType: "late_fee_rule", ResourceID: id, After: map[string]any{"feeTypeIds": in.FeeTypeIDs}})
	},
	Constraints: map[string]crud.FieldError{
		"late_fee_rules_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another late fee rule already uses this code."},
		"late_fee_rules_percent_ck":     {Field: "value", Code: "out_of_range", Message: "A percentage cannot be more than 100%."},
	},
}

// Service reads and writes late fee rules.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Rule, Input] {
	return resource.Store[Rule, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of rules.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Rule], error) {
	var conds []resource.Cond
	if f.ValueType != "" {
		conds = append(conds, resource.Cond{SQL: "value_type = ?", Args: []any{f.ValueType}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	if f.FeeTypeID != "" {
		conds = append(conds, resource.Cond{SQL: "EXISTS (SELECT 1 FROM late_fee_rule_fee_types x WHERE x.rule_id = late_fee_rules.id AND x.fee_type_id::text = ?)", Args: []any{f.FeeTypeID}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one rule.
func (s Service) Get(ctx context.Context, id string) (Rule, error) { return s.store().Get(ctx, id) }

// Create adds a rule with its fee types.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Rule, error) {
	out, err := s.store().Create(ctx, a, in)
	if err != nil {
		return out, err
	}
	return s.Get(ctx, out.ID) // read again: the fee types are saved after the row
}

// Update replaces a rule and its fee types.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Rule, error) {
	if _, err := s.store().Update(ctx, a, id, in); err != nil {
		return Rule{}, err
	}
	return s.Get(ctx, id)
}

// Delete soft-deletes a rule.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
