// Package transportfees implements FEE-12 Transport Fees: the rates a school charges for transport, fixed or per
// kilometre, in paise, for a group of students: all, new or existing students, students who use transport, one route,
// one stop or chosen students (by student code). When the institute has the transport module (TRN) a route or stop
// rate points at the route or stop by id and shows its name; without it the route or stop is named in free text
// (A-32). Billing them to students needs routes and distances (TRN); until then they are reference rates.
package transportfees

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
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
	RouteID          *string   `json:"routeId"`
	RouteCode        *string   `json:"routeCode"`
	RouteName        *string   `json:"routeName"`
	StopID           *string   `json:"stopId"`
	StopCode         *string   `json:"stopCode"`
	StopName         *string   `json:"stopName"`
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

// Input is what create and replace accept. RouteID or StopID points at the route or stop (transport module on);
// AppliesToRef names it in free text (module off). StudentCodes lists the chosen students' codes, separated by commas,
// spaces or new lines.
type Input struct {
	Code, ChargeType, TransportType, BillingFrequency, AppliesTo, EffectiveFrom string
	Amount                                                                      int
	EffectiveUntil, Remarks, AppliesToRef, StudentCodes                         *string
	RouteID, StopID                                                             *string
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
type Filter struct {
	ChargeType, TransportType, Status string
	// Unlinked true lists the route and stop rates that name their route or stop in text only (not by id); false the
	// others.
	Unlinked *bool
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "amount": "amount", "effectiveFrom": "effective_from", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

func scan(r resource.Scanner) (Rate, error) {
	var x Rate
	err := r.Scan(&x.ID, &x.Code, &x.ChargeType, &x.TransportType, &x.Amount, &x.BillingFrequency, &x.AppliesTo, &x.AppliesToRef,
		&x.RouteID, &x.RouteCode, &x.RouteName, &x.StopID, &x.StopCode, &x.StopName, &x.StudentCodes, &x.EffectiveFrom, &x.EffectiveUntil, &x.Remarks, &x.Status, &x.CreatedAt, &x.UpdatedAt)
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
	// A route rate keeps a route (by id, or else by name) and a stop rate a stop; whether the id or the name is required
	// depends on the transport module and is checked in the write transaction.
	in.AppliesToRef, in.RouteID, in.StopID = crud.TrimPtr(in.AppliesToRef), crud.TrimPtr(in.RouteID), crud.TrimPtr(in.StopID)
	switch in.AppliesTo {
	case "route":
		in.StopID = nil
	case "stop":
		in.RouteID = nil
	default:
		in.AppliesToRef, in.RouteID, in.StopID = nil, nil, nil
	}
	for _, x := range []struct {
		field string
		id    *string
	}{{"routeId", in.RouteID}, {"stopId", in.StopID}} {
		if x.id != nil && !refs.IsUUID(*x.id) {
			errs.Add(x.field, "invalid", "Choose the "+strings.TrimSuffix(x.field, "Id")+" from the list.")
		}
	}
	if in.RouteID != nil || in.StopID != nil {
		in.AppliesToRef = nil // the name comes from the route or stop
	} else {
		errs.Optional("appliesToRef", "the name", in.AppliesToRef, 100)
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
	Columns: `id::text, code, charge_type, transport_type, amount, billing_frequency, applies_to,
		COALESCE(` + routeColumn("name") + `, ` + stopColumn("name") + `, applies_to_ref),
		route_id::text, ` + routeColumn("code") + `, ` + routeColumn("name") + `, stop_id::text, ` + stopColumn("code") + `, ` + stopColumn("name") + `,
		` + studentCodesColumn + `,
		effective_from::text, effective_until::text, remarks, status, created_at, updated_at`,
	Scan: scan, ID: func(x Rate) string { return x.ID },
	WriteColumns: []string{"code", "charge_type", "transport_type", "amount", "billing_frequency", "applies_to", "applies_to_ref", "route_id", "stop_id", "effective_from", "effective_until", "remarks", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.ChargeType, in.TransportType, in.Amount, in.BillingFrequency, in.AppliesTo, in.AppliesToRef, in.RouteID, in.StopID, in.EffectiveFrom, in.EffectiveUntil, in.Remarks, in.Status}
	},
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		if in.AppliesTo == "route" || in.AppliesTo == "stop" {
			return checkPlace(ctx, tx, id, in)
		}
		// every chosen code must be a student of the school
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

// routeColumn and stopColumn read one column of the route or stop a rate points at.
func routeColumn(col string) string {
	return `(SELECT r.` + col + ` FROM transport_routes r WHERE r.tenant_id = transport_fee_rates.tenant_id AND r.id = transport_fee_rates.route_id)`
}

func stopColumn(col string) string {
	return `(SELECT s.` + col + ` FROM transport_stops s WHERE s.tenant_id = transport_fee_rates.tenant_id AND s.id = transport_fee_rates.stop_id)`
}

// checkPlace applies A-32 (f) to a route or stop rate. With the transport module the rate must point at a live route
// or stop of the school by id; the row is locked for share so that a delete of that route or stop, which locks it for
// update and then counts the rates using it, cannot miss this one. Without the module the id is refused and the name
// is required. rateID is empty on create.
//
// An inactive route or stop (A-42 c) is refused on create, and on update when the rate moves to it or is switched from
// inactive to active. A rate already on it keeps it and may still be edited (amount, notes) whether it is active or
// inactive, so making a route or stop inactive never blocks the rates that use it.
func checkPlace(ctx context.Context, tx pgx.Tx, rateID string, in Input) error {
	field, id, table, column, noun := "routeId", in.RouteID, "transport_routes", "route_id", "route"
	if in.AppliesTo == "stop" {
		field, id, table, column, noun = "stopId", in.StopID, "transport_stops", "stop_id", "stop"
	}
	var on bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenant_modules WHERE module_code = 'trn' AND enabled)`).Scan(&on); err != nil {
		return err
	}
	switch {
	case !on && id != nil:
		return crud.FieldErrors{{Field: field, Code: "module_off", Message: "This school does not use the transport module: name the " + noun + " instead."}}
	case !on && in.AppliesToRef == nil:
		return crud.FieldErrors{{Field: "appliesToRef", Code: "required", Message: "Enter the " + noun + " name."}}
	case !on:
		return nil
	case id == nil:
		return crud.FieldErrors{{Field: field, Code: "required", Message: "Choose the " + noun + "."}}
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM `+table+` WHERE id = $1::uuid AND deleted_at IS NULL FOR SHARE`, *id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return crud.FieldErrors{{Field: field, Code: "not_found", Message: "This " + noun + " does not exist."}}
	}
	if err != nil || status != "inactive" {
		return err
	}
	if rateID != "" {
		var before *string
		var beforeStatus string
		if err := tx.QueryRow(ctx, `SELECT `+column+`::text, status FROM transport_fee_rates WHERE id::text = $1`, rateID).Scan(&before, &beforeStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if before != nil && *before == *id && (in.Status != "active" || beforeStatus == "active") {
			return nil // the rate stays on its route or stop and is not being switched back to active
		}
	}
	return crud.FieldErrors{{Field: field, Code: "inactive", Message: "This " + noun + " is inactive: choose an active " + noun + ", or save the rate as inactive."}}
}

// Linked is a rate LinkNamedRates pointed at a route or stop.
type Linked struct{ ID, Code, AppliesTo, Ref, TargetID string }

// linkSQL is the A-32 matching of migration 000094, for routes or stops: only in an institute with the transport
// module, only live rates that name their route (stop) in text; the text is a route's code (codes are unique,
// ignoring case) or else the name of exactly one route. Anything else keeps its text. The route or stop is locked for
// share, as on a write, so that a delete running at the same time cannot miss the rate.
const linkSQL = `WITH cand AS (
	SELECT f.id AS rate_id, f.code, f.applies_to_ref AS ref, x.id AS target, lower(x.code) = lower(btrim(f.applies_to_ref)) AS by_code
	FROM transport_fee_rates f
	JOIN tenant_modules m ON m.tenant_id = f.tenant_id AND m.module_code = 'trn' AND m.enabled
	JOIN %[1]s x ON x.tenant_id = f.tenant_id AND x.deleted_at IS NULL
		AND (lower(x.code) = lower(btrim(f.applies_to_ref)) OR lower(x.name) = lower(btrim(f.applies_to_ref)))
	WHERE f.applies_to = '%[2]s' AND f.deleted_at IS NULL AND f.applies_to_ref IS NOT NULL
	FOR SHARE OF x
), pick AS (
	SELECT rate_id, code, ref, COALESCE((array_agg(target) FILTER (WHERE by_code))[1],
		CASE WHEN count(*) FILTER (WHERE NOT by_code) = 1 THEN (array_agg(target) FILTER (WHERE NOT by_code))[1] END) AS target
	FROM cand GROUP BY rate_id, code, ref
)
UPDATE transport_fee_rates f SET %[3]s = p.target, applies_to_ref = NULL FROM pick p WHERE f.id = p.rate_id AND p.target IS NOT NULL
RETURNING f.id::text, p.code, p.ref, p.target::text`

// LinkNamedRates points the route and stop rates of the institute bound to tx (tenant tier) that name their route or
// stop in text at the route or stop, with the matching of the A-32 backfill (migration 000094). It runs when an
// institute gains the transport module (A-42 d); without the module it changes nothing. Rates it cannot match keep
// their text and stay listed by unlinked=true. It returns the rates it linked.
func LinkNamedRates(ctx context.Context, tx pgx.Tx) ([]Linked, error) {
	var out []Linked
	for _, k := range [][3]string{{"transport_routes", "route", "route_id"}, {"transport_stops", "stop", "stop_id"}} {
		rows, err := tx.Query(ctx, fmt.Sprintf(linkSQL, k[0], k[1], k[2]))
		if err != nil {
			return nil, err
		}
		got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Linked, error) {
			l := Linked{AppliesTo: k[1]}
			return l, r.Scan(&l.ID, &l.Code, &l.Ref, &l.TargetID)
		})
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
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
	if f.Unlinked != nil {
		conds = append(conds, resource.Cond{SQL: unlinkedSQL + " = ?", Args: []any{*f.Unlinked}})
	}
	return s.store().List(ctx, q, conds...)
}

// unlinkedSQL is true for a route or stop rate that names its route or stop in text only: one the A-32 backfill
// (migration 000094) or LinkNamedRates (the module turned on) could not match, or any written while the module was off.
const unlinkedSQL = `(applies_to IN ('route', 'stop') AND route_id IS NULL AND stop_id IS NULL)`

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
