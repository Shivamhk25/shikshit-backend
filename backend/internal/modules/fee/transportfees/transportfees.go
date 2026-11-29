// Package transportfees implements FEE-12 Transport Fees: the rates a school charges for transport, fixed or per
// kilometre, in paise. Billing them to students needs routes and distances (TRN); until then they are reference rates.
package transportfees

import (
	"context"
	"strings"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the rate does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxPaise is the largest amount accepted (₹1 crore).
const MaxPaise = 1_000_000_000

// Rate is a transport fee rate as the API shows it.
type Rate struct {
	ID               string    `json:"id"`
	Code             string    `json:"code"`
	ChargeType       string    `json:"chargeType"`
	TransportType    string    `json:"transportType"`
	Amount           int       `json:"amount"`
	Currency         string    `json:"currency"`
	BillingFrequency string    `json:"billingFrequency"`
	AppliesTo        string    `json:"appliesTo"`
	EffectiveFrom    string    `json:"effectiveFrom"`
	EffectiveUntil   *string   `json:"effectiveUntil"`
	Remarks          *string   `json:"remarks"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, ChargeType, TransportType, BillingFrequency, AppliesTo, EffectiveFrom string
	Amount                                                                      int
	EffectiveUntil, Remarks                                                     *string
	Status                                                                      string
}

// Filter narrows a list.
type Filter struct{ ChargeType, TransportType, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "amount": "amount", "effectiveFrom": "effective_from", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

func scan(r resource.Scanner) (Rate, error) {
	var x Rate
	err := r.Scan(&x.ID, &x.Code, &x.ChargeType, &x.TransportType, &x.Amount, &x.BillingFrequency, &x.AppliesTo, &x.EffectiveFrom, &x.EffectiveUntil, &x.Remarks, &x.Status, &x.CreatedAt, &x.UpdatedAt)
	x.Currency = "INR"
	return x, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.EffectiveFrom, in.Remarks, in.EffectiveUntil = strings.TrimSpace(in.Code), strings.TrimSpace(in.EffectiveFrom), crud.TrimPtr(in.Remarks), crud.TrimPtr(in.EffectiveUntil)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Choice("chargeType", in.ChargeType, "fixed", "per_km")
	errs.Choice("transportType", in.TransportType, "bus", "van", "auto", "other")
	errs.Choice("billingFrequency", in.BillingFrequency, "once", "monthly", "quarterly", "half_yearly", "annually")
	errs.Choice("appliesTo", in.AppliesTo, "all", "new_students", "existing_students")
	if in.Amount <= 0 || in.Amount > MaxPaise {
		errs.Add("amount", "out_of_range", "Enter an amount above zero (at most ₹1 crore).")
	}
	_, e1 := time.Parse("2006-01-02", in.EffectiveFrom)
	if e1 != nil {
		errs.Add("effectiveFrom", "invalid_date", "Enter the start date as YYYY-MM-DD.")
	}
	if in.EffectiveUntil != nil {
		if _, err := time.Parse("2006-01-02", *in.EffectiveUntil); err != nil {
			errs.Add("effectiveUntil", "invalid_date", "Enter the end date as YYYY-MM-DD.")
		} else if e1 == nil && *in.EffectiveUntil < in.EffectiveFrom {
			errs.Add("effectiveUntil", "before_start", "The end date cannot be before the start date.")
		}
	}
	errs.Optional("remarks", "remarks", in.Remarks, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Rate, Input]{
	Table: "transport_fee_rates", Action: "transport_fees", ResourceType: "transport_fee",
	Columns: `id::text, code, charge_type, transport_type, amount, billing_frequency, applies_to, effective_from::text, effective_until::text, remarks, status, created_at, updated_at`,
	Scan:    scan, ID: func(x Rate) string { return x.ID },
	WriteColumns: []string{"code", "charge_type", "transport_type", "amount", "billing_frequency", "applies_to", "effective_from", "effective_until", "remarks", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.ChargeType, in.TransportType, in.Amount, in.BillingFrequency, in.AppliesTo, in.EffectiveFrom, in.EffectiveUntil, in.Remarks, in.Status}
	},
	SearchColumns: []string{"code", "remarks"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"transport_fee_rates_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another transport fee already uses this code."},
		"transport_fee_rates_dates_ck":       {Field: "effectiveUntil", Code: "before_start", Message: "The end date cannot be before the start date."},
	},
}

// Service reads and writes transport fee rates.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Rate, Input] {
	return resource.Store[Rate, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of rates.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Rate], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"charge_type", f.ChargeType}, {"transport_type", f.TransportType}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one rate.
func (s Service) Get(ctx context.Context, id string) (Rate, error) { return s.store().Get(ctx, id) }

// Create adds a rate.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Rate, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a rate.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Rate, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a rate.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
