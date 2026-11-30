// Package transportfees implements FEE-12 Transport Fees: the rates a school charges for transport, fixed or per
// kilometre, in paise, for a group of students: all, new or existing students, students who use transport, one route,
// one stop (named until TRN has routes) or chosen students (by student code). Billing them to students needs routes and
// distances (TRN); until then they are reference rates.
package transportfees

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
	AppliesToRef     *string   `json:"appliesToRef"`
	StudentCodes     *string   `json:"studentCodes"`
	EffectiveFrom    string    `json:"effectiveFrom"`
	EffectiveUntil   *string   `json:"effectiveUntil"`
	Remarks          *string   `json:"remarks"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// AppliesTo are the groups a rate can apply to.
var AppliesTo = []string{"all", "new_students", "existing_students", "transport_users", "route", "stop", "chosen_students"}

// MaxStudents is the most students one rate may list.
const MaxStudents = 500

// Input is what create and replace accept. AppliesToRef names the route or stop; StudentCodes lists the chosen
// students' codes, separated by commas, spaces or new lines.
type Input struct {
	Code, ChargeType, TransportType, BillingFrequency, AppliesTo, EffectiveFrom string
	Amount                                                                      int
	EffectiveUntil, Remarks, AppliesToRef, StudentCodes                         *string
	Status                                                                      string
}

// codes splits a list of student codes, dropping repeats (case-insensitive) and keeping the first spelling.
func codes(v *string) []string {
	if v == nil {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, c := range strings.FieldsFunc(*v, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		if k := strings.ToLower(c); !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// Filter narrows a list.
type Filter struct{ ChargeType, TransportType, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "amount": "amount", "effectiveFrom": "effective_from", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

func scan(r resource.Scanner) (Rate, error) {
	var x Rate
	err := r.Scan(&x.ID, &x.Code, &x.ChargeType, &x.TransportType, &x.Amount, &x.BillingFrequency, &x.AppliesTo, &x.AppliesToRef, &x.StudentCodes, &x.EffectiveFrom, &x.EffectiveUntil, &x.Remarks, &x.Status, &x.CreatedAt, &x.UpdatedAt)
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
	errs.Choice("appliesTo", in.AppliesTo, AppliesTo...)
	in.AppliesToRef = crud.TrimPtr(in.AppliesToRef)
	if in.AppliesTo == "route" || in.AppliesTo == "stop" {
		errs.Required("appliesToRef", "the "+in.AppliesTo+" name", derefOr(in.AppliesToRef), 100)
	} else {
		in.AppliesToRef = nil
	}
	list := codes(in.StudentCodes)
	in.StudentCodes = nil
	switch {
	case in.AppliesTo != "chosen_students":
	case len(list) == 0:
		errs.Add("studentCodes", "required", "Enter the codes of the chosen students.")
	case len(list) > MaxStudents:
		errs.Add("studentCodes", "too_many", "Choose at most 500 students.")
	default:
		joined := strings.Join(list, ", ")
		in.StudentCodes = &joined
	}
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
	Columns: `id::text, code, charge_type, transport_type, amount, billing_frequency, applies_to, applies_to_ref, ` + studentCodesColumn + `,
		effective_from::text, effective_until::text, remarks, status, created_at, updated_at`,
	Scan: scan, ID: func(x Rate) string { return x.ID },
	WriteColumns: []string{"code", "charge_type", "transport_type", "amount", "billing_frequency", "applies_to", "applies_to_ref", "effective_from", "effective_until", "remarks", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.ChargeType, in.TransportType, in.Amount, in.BillingFrequency, in.AppliesTo, in.AppliesToRef, in.EffectiveFrom, in.EffectiveUntil, in.Remarks, in.Status}
	},
	// every chosen code must be a student of the school
	Check: func(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
		list := codes(in.StudentCodes)
		if len(list) == 0 {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT c FROM unnest($1::text[]) c WHERE NOT EXISTS (SELECT 1 FROM students s WHERE lower(s.registration_code) = lower(c) AND s.deleted_at IS NULL) ORDER BY c LIMIT 5`, list)
		if err != nil {
			return err
		}
		missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return crud.FieldErrors{{Field: "studentCodes", Code: "not_found", Message: "No student has the code " + strings.Join(missing, ", ") + "."}}
		}
		return nil
	},
	AfterWrite: func(ctx context.Context, tx pgx.Tx, a audit.Actor, id string, in Input) error {
		if _, err := tx.Exec(ctx, `DELETE FROM transport_fee_rate_students WHERE rate_id::text = $1`, id); err != nil {
			return err
		}
		list := codes(in.StudentCodes)
		if len(list) == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO transport_fee_rate_students (tenant_id, rate_id, student_id)
			SELECT s.tenant_id, $1::uuid, s.id FROM students s WHERE lower(s.registration_code) = ANY($2::text[]) AND s.deleted_at IS NULL`, id, lowered(list)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "transport_fees.students", ResourceType: "transport_fee", ResourceID: id, After: map[string]any{"studentCodes": list}})
	},
	SearchColumns: []string{"code", "remarks"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"transport_fee_rates_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another transport fee already uses this code."},
		"transport_fee_rates_dates_ck":       {Field: "effectiveUntil", Code: "before_start", Message: "The end date cannot be before the start date."},
		"transport_fee_rates_ref_ck":         {Field: "appliesToRef", Code: "required", Message: "Name the route or stop."},
	},
}

// studentCodesColumn is the rate's chosen students' codes, in order, or null when none.
const studentCodesColumn = `(SELECT string_agg(st.registration_code, ', ' ORDER BY st.registration_code)
	FROM transport_fee_rate_students x JOIN students st ON st.tenant_id = x.tenant_id AND st.id = x.student_id
	WHERE x.tenant_id = transport_fee_rates.tenant_id AND x.rate_id = transport_fee_rates.id)`

func lowered(list []string) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = strings.ToLower(c)
	}
	return out
}

func derefOr(v *string) string {
	if v == nil {
		return ""
	}
	return *v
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
	x, err := s.store().Create(ctx, a, in)
	if err != nil {
		return x, err
	}
	return s.Get(ctx, x.ID) // read again: the chosen students are linked after the row is written
}

// Update replaces a rate.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Rate, error) {
	x, err := s.store().Update(ctx, a, id, in)
	if err != nil {
		return x, err
	}
	return s.Get(ctx, x.ID)
}

// Delete soft-deletes a rate.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
