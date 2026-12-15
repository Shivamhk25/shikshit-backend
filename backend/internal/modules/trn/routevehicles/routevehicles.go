// Package routevehicles implements TRN-16 Transport Route Vehicle Mappings: which vehicle runs a route, from which day
// to which day, with the start times of the morning and evening trips. A vehicle serves one route at a time; a route
// may have several vehicles, which each assignment reports. Drivers and caretakers (TRN-11, TRN-12) come later.
package routevehicles

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the assignment does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// RouteVehicle is one assignment of a vehicle to a route as the API shows it.
type RouteVehicle struct {
	ID                   string    `json:"id"`
	RouteID              string    `json:"routeId"`
	RouteCode            string    `json:"routeCode"`
	RouteName            string    `json:"routeName"`
	VehicleID            string    `json:"vehicleId"`
	VehicleCode          string    `json:"vehicleCode"`
	RegistrationNumber   string    `json:"registrationNumber"`
	Seats                int       `json:"seats"`
	VehicleStatus        string    `json:"vehicleStatus"`
	EffectiveFrom        string    `json:"effectiveFrom"`
	EffectiveTo          *string   `json:"effectiveTo"`
	MorningTripStart     *string   `json:"morningTripStart"`
	EveningTripStart     *string   `json:"eveningTripStart"`
	Status               string    `json:"status"`
	Remarks              *string   `json:"remarks"`
	OtherVehiclesOnRoute int       `json:"otherVehiclesOnRoute"`
	CreatedAt            time.Time `json:"createdAt"`
	UpdatedAt            time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. An empty EffectiveTo means until further notice.
type Input struct {
	RouteID, VehicleID                 string
	EffectiveFrom                      string
	EffectiveTo                        *string
	MorningTripStart, EveningTripStart *string
	Status                             string
	Remarks                            *string
}

// Filter narrows a list.
type Filter struct{ RouteID, VehicleID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"routeName": "route_name", "vehicleCode": "vehicle_code", "effectiveFrom": "effective_from", "effectiveTo": "effective_to", "createdAt": "created_at"}

// DefaultSort lists each route's assignments by start date.
const DefaultSort = "routeName,effectiveFrom"

const (
	table     = "transport_route_vehicles"
	routeOf   = `FROM transport_routes r WHERE r.tenant_id = ` + table + `.tenant_id AND r.id = ` + table + `.route_id`
	vehicleOf = `FROM transport_vehicles v WHERE v.tenant_id = ` + table + `.tenant_id AND v.id = ` + table + `.vehicle_id`
	// the days of an assignment, both ends included; an empty end has no limit
	days = `daterange(effective_from, effective_to, '[]')`
)

var columns = `id::text, route_id::text, (SELECT r.code ` + routeOf + `) AS route_code, (SELECT r.name ` + routeOf + `) AS route_name,
	vehicle_id::text, (SELECT v.code ` + vehicleOf + `) AS vehicle_code, (SELECT v.registration_number ` + vehicleOf + `),
	(SELECT v.seating_capacity ` + vehicleOf + `), (SELECT v.status ` + vehicleOf + `),
	effective_from::text, effective_to::text, morning_trip_start, evening_trip_start, status, remarks,
	CASE WHEN status = 'active' THEN (SELECT count(*)::int FROM ` + table + ` o WHERE o.tenant_id = ` + table + `.tenant_id
		AND o.route_id = ` + table + `.route_id AND o.id <> ` + table + `.id AND o.deleted_at IS NULL AND o.status = 'active'
		AND daterange(o.effective_from, o.effective_to, '[]') && daterange(` + table + `.effective_from, ` + table + `.effective_to, '[]')) ELSE 0 END,
	created_at, updated_at`

func scan(r resource.Scanner) (RouteVehicle, error) {
	var x RouteVehicle
	err := r.Scan(&x.ID, &x.RouteID, &x.RouteCode, &x.RouteName, &x.VehicleID, &x.VehicleCode, &x.RegistrationNumber, &x.Seats, &x.VehicleStatus,
		&x.EffectiveFrom, &x.EffectiveTo, &x.MorningTripStart, &x.EveningTripStart, &x.Status, &x.Remarks, &x.OtherVehiclesOnRoute, &x.CreatedAt, &x.UpdatedAt)
	return x, err
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Normalise trims, defaults and validates one assignment on its own; whether the vehicle is free is checked when it
// is written.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.RouteID, in.VehicleID, in.EffectiveFrom = strings.TrimSpace(in.RouteID), strings.TrimSpace(in.VehicleID), strings.TrimSpace(in.EffectiveFrom)
	in.EffectiveTo, in.MorningTripStart, in.EveningTripStart = crud.TrimPtr(in.EffectiveTo), crud.TrimPtr(in.MorningTripStart), crud.TrimPtr(in.EveningTripStart)
	in.Remarks = crud.TrimPtr(in.Remarks)
	if in.Status == "" {
		in.Status = "active"
	}
	refs.Require(&errs, "routeId", "a route", in.RouteID)
	refs.Require(&errs, "vehicleId", "a vehicle", in.VehicleID)
	if in.EffectiveTo != nil {
		errs.DateRange("effectiveFrom", "effectiveTo", in.EffectiveFrom, *in.EffectiveTo)
	} else if _, err := time.Parse(crud.DateLayout, in.EffectiveFrom); err != nil {
		errs.Add("effectiveFrom", "invalid_date", "Enter a valid date.")
	}
	for _, f := range []struct {
		name string
		v    *string
	}{{"morningTripStart", in.MorningTripStart}, {"eveningTripStart", in.EveningTripStart}} {
		if f.v != nil && !hhmm.MatchString(*f.v) {
			errs.Add(f.name, "invalid_time", "Enter a time as HH:MM, for example 07:15.")
		}
	}
	errs.Choice("status", in.Status, "active", "inactive")
	errs.Optional("remarks", "remarks", in.Remarks, 500)
	return in, errs.OrNil()
}

// check runs inside the write transaction. The route is share-locked and the vehicle locked for update, so neither
// can be deleted meanwhile, and two assignments of one vehicle are checked one after the other, never side by side.
//
// An active assignment needs a vehicle that is not out of use (founder answer A-36): an inactive vehicle is refused,
// one under maintenance is allowed and shows as the vehicleStatus conflict. An inactive assignment may keep an
// inactive vehicle.
func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var vehicleStatus string
	for _, r := range []struct {
		field, sql, msg string
		into            any
	}{
		{"routeId", `SELECT 1 FROM transport_routes WHERE id::text = $1 AND deleted_at IS NULL FOR SHARE`, "This route does not exist.", new(int)},
		{"vehicleId", `SELECT status FROM transport_vehicles WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, "This vehicle does not exist.", &vehicleStatus},
	} {
		ref := in.RouteID
		if r.field == "vehicleId" {
			ref = in.VehicleID
		}
		if err := tx.QueryRow(ctx, r.sql, ref).Scan(r.into); errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: r.field, Code: "not_found", Message: r.msg}}
		} else if err != nil {
			return err
		}
	}
	if in.Status != "active" {
		return nil
	}
	if vehicleStatus == "inactive" {
		return crud.FieldErrors{{Field: "vehicleId", Code: "vehicle_inactive", Message: "This vehicle is marked inactive. Make it active again or choose another vehicle."}}
	}
	var code, from string
	var to *string
	err := tx.QueryRow(ctx, `SELECT (SELECT r.code `+routeOf+`), effective_from::text, effective_to::text FROM `+table+`
		WHERE vehicle_id::text = $1 AND id::text <> $2 AND deleted_at IS NULL AND status = 'active'
			AND `+days+` && daterange($3::date, $4::date, '[]')
		ORDER BY effective_from LIMIT 1`, in.VehicleID, id, in.EffectiveFrom, in.EffectiveTo).Scan(&code, &from, &to)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	until := "with no end date"
	if to != nil {
		until = "to " + *to
	}
	return crud.FieldErrors{{Field: "vehicleId", Code: "overlap", Message: fmt.Sprintf(
		"This vehicle already runs route %s from %s %s. A vehicle serves one route at a time: end that assignment first or choose other dates.", code, from, until)}}
}

var spec = resource.Spec[RouteVehicle, Input]{
	Table: table, Action: "transport_route_vehicles", ResourceType: "transport_route_vehicle",
	Columns: columns, Scan: scan, ID: func(x RouteVehicle) string { return x.ID },
	WriteColumns: []string{"route_id", "vehicle_id", "effective_from", "effective_to", "morning_trip_start", "evening_trip_start", "status", "remarks"},
	Args: func(in Input) []any {
		return []any{in.RouteID, in.VehicleID, in.EffectiveFrom, in.EffectiveTo, in.MorningTripStart, in.EveningTripStart, in.Status, in.Remarks}
	},
	SearchColumns: []string{"remarks", "(SELECT r.name " + routeOf + ")", "(SELECT r.code " + routeOf + ")", "(SELECT v.code " + vehicleOf + ")",
		"(SELECT v.registration_number " + vehicleOf + ")"},
	Sorts: SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"transport_route_vehicles_tenant_id_route_id_fkey":   {Field: "routeId", Code: "not_found", Message: "This route does not exist."},
		"transport_route_vehicles_tenant_id_vehicle_id_fkey": {Field: "vehicleId", Code: "not_found", Message: "This vehicle does not exist."},
	},
}

// Service reads and writes route vehicle assignments.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[RouteVehicle, Input] {
	return resource.Store[RouteVehicle, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of assignments.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[RouteVehicle], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"route_id::text", f.RouteID}, {"vehicle_id::text", f.VehicleID}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one assignment.
func (s Service) Get(ctx context.Context, id string) (RouteVehicle, error) {
	return s.store().Get(ctx, id)
}

// Create assigns a vehicle to a route unless the vehicle is already busy on one of those days.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (RouteVehicle, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an assignment's fields, with the same check.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (RouteVehicle, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an assignment.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
