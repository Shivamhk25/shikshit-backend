// Package routestops implements TRN-19 Transport Route Stop Mappings: the stops a route serves, in order, with the
// pickup and drop times at each. Stop numbers run 1, 2, 3 ... per route without gaps. Every write that renumbers holds
// a lock on the route row, so two people adding stops to one route at once cannot take the same number, and a route
// or stop that is being mapped cannot be deleted at the same moment.
package routestops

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

// ErrNotFound is returned when the route stop does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// StopTypes say whether students board at a stop, get off there, or both.
var StopTypes = []string{"pickup", "drop", "both"}

// MaxStops is the most stops one route may have.
const MaxStops = 200

// RouteStop is one stop of a route as the API shows it.
type RouteStop struct {
	ID                         string    `json:"id"`
	RouteID                    string    `json:"routeId"`
	RouteCode                  string    `json:"routeCode"`
	RouteName                  string    `json:"routeName"`
	StopID                     string    `json:"stopId"`
	StopCode                   string    `json:"stopCode"`
	StopName                   string    `json:"stopName"`
	StopNumber                 int       `json:"stopNumber"`
	StopType                   string    `json:"stopType"`
	PickupArrival              *string   `json:"pickupArrival"`
	PickupDeparture            *string   `json:"pickupDeparture"`
	DropArrival                *string   `json:"dropArrival"`
	DropDeparture              *string   `json:"dropDeparture"`
	DistanceFromPreviousMeters *int      `json:"distanceFromPreviousMeters"`
	Remarks                    *string   `json:"remarks"`
	Status                     string    `json:"status"`
	CreatedAt                  time.Time `json:"createdAt"`
	UpdatedAt                  time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. StopNumber 0 means "at the end".
type Input struct {
	RouteID, StopID                                            string
	StopNumber                                                 int
	StopType                                                   string
	PickupArrival, PickupDeparture, DropArrival, DropDeparture *string
	DistanceFromPreviousMeters                                 *int
	Remarks                                                    *string
	Status                                                     string
}

// Filter narrows a list.
type Filter struct{ RouteID, StopID, StopType, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"routeName": "route_name", "stopNumber": "stop_number", "stopName": "stop_name", "stopType": "stop_type", "createdAt": "created_at"}

// DefaultSort lists each route's stops in order.
const DefaultSort = "routeName,stopNumber"

const (
	routeOf = `FROM transport_routes r WHERE r.tenant_id = transport_route_stops.tenant_id AND r.id = transport_route_stops.route_id`
	stopOf  = `FROM transport_stops s WHERE s.tenant_id = transport_route_stops.tenant_id AND s.id = transport_route_stops.stop_id`
)

var columns = `id::text, route_id::text, (SELECT r.code ` + routeOf + `) AS route_code, (SELECT r.name ` + routeOf + `) AS route_name,
	stop_id::text, (SELECT s.code ` + stopOf + `) AS stop_code, (SELECT s.name ` + stopOf + `) AS stop_name,
	stop_number, stop_type, pickup_arrival, pickup_departure, drop_arrival, drop_departure, distance_from_previous_meters,
	remarks, status, created_at, updated_at`

func scan(r resource.Scanner) (RouteStop, error) {
	var x RouteStop
	err := r.Scan(&x.ID, &x.RouteID, &x.RouteCode, &x.RouteName, &x.StopID, &x.StopCode, &x.StopName, &x.StopNumber, &x.StopType,
		&x.PickupArrival, &x.PickupDeparture, &x.DropArrival, &x.DropDeparture, &x.DistanceFromPreviousMeters, &x.Remarks, &x.Status, &x.CreatedAt, &x.UpdatedAt)
	return x, err
}

// Normalise trims, defaults and validates one route stop on its own; the order of times along the route is checked
// when the stop is written.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.RouteID, in.StopID = strings.TrimSpace(in.RouteID), strings.TrimSpace(in.StopID)
	in.Remarks = crud.TrimPtr(in.Remarks)
	if in.Status == "" {
		in.Status = "active"
	}
	refs.Require(&errs, "routeId", "a route", in.RouteID)
	refs.Require(&errs, "stopId", "a stop", in.StopID)
	errs.Range("stopNumber", "stop number", in.StopNumber, 0, MaxStops)
	errs.Choice("stopType", in.StopType, StopTypes...)
	for _, run := range []struct {
		name             string
		arrive, depart   **string
		arriveF, departF string
	}{{"pickup", &in.PickupArrival, &in.PickupDeparture, "pickupArrival", "pickupDeparture"}, {"drop", &in.DropArrival, &in.DropDeparture, "dropArrival", "dropDeparture"}} {
		*run.arrive, *run.depart = crud.TrimPtr(*run.arrive), crud.TrimPtr(*run.depart)
		okA, okD := clock(&errs, run.arriveF, *run.arrive), clock(&errs, run.departF, *run.depart)
		if okA && okD && *run.arrive != nil && *run.depart != nil && **run.depart < **run.arrive {
			errs.Add(run.departF, "before_arrival", "The bus cannot leave before it arrives.")
		}
	}
	if d := in.DistanceFromPreviousMeters; d != nil {
		errs.Range("distanceFromPreviousMeters", "distance from the previous stop", *d, 0, 500000)
	}
	errs.Optional("remarks", "remarks", in.Remarks, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// clock reports whether an optional time is empty or written HH:MM (24-hour).
func clock(errs *crud.FieldErrors, field string, v *string) bool {
	if v != nil && !hhmm.MatchString(*v) {
		errs.Add(field, "invalid_time", "Enter a time as HH:MM, for example 07:45.")
		return false
	}
	return true
}

// Timing is one active stop of a route with its times, in stop order.
type Timing struct {
	Number                                                     int
	Name                                                       string
	PickupArrival, PickupDeparture, DropArrival, DropDeparture *string
}

// TimesInOrder checks the times of a route's active stops, given in stop order. Stops without times for a run are
// skipped.
//
// Pickup: no time is earlier than a time before it in stop order (arrival, then departure, of stop 1, then stop 2 ...).
//
// Drop: the evening run may visit the stops in reverse (founder answer A-36), so drop times only have to run one way:
// never going back as the stop number rises, or never going forward. The first two stops whose times differ set the
// direction; every later stop must follow it.
func TimesInOrder(stops []Timing) error {
	var last string
	var lastStop Timing
	for _, st := range stops {
		for _, v := range []*string{st.PickupArrival, st.PickupDeparture} {
			if v == nil {
				continue
			}
			if *v < last {
				return crud.FieldErrors{{Field: "pickupArrival", Code: "out_of_order", Message: fmt.Sprintf(
					"Pickup times must follow the stop order: stop %d (%s) is at %s, before %s at stop %d (%s).",
					st.Number, st.Name, *v, last, lastStop.Number, lastStop.Name)}}
			}
			last, lastStop = *v, st
		}
	}
	return dropOneWay(stops)
}

// dropSpan is one stop's drop times: from the arrival to the departure (either alone when only one is set).
type dropSpan struct {
	st          Timing
	first, last string
}

func dropOneWay(stops []Timing) error {
	var spans []dropSpan
	for _, st := range stops {
		a, d := st.DropArrival, st.DropDeparture
		if a == nil {
			a = d
		}
		if d == nil {
			d = a
		}
		if a != nil {
			spans = append(spans, dropSpan{st, *a, *d})
		}
	}
	dir := 0 // 1: later as the stop number rises; -1: earlier; 0: not known yet (all in the same minute so far)
	for i := 1; i < len(spans); i++ {
		a, b := spans[i-1], spans[i]
		later, earlier := a.last <= b.first, b.last <= a.first
		switch {
		case dir == 0 && later && earlier:
		case dir == 0 && later:
			dir = 1
		case dir == 0 && earlier:
			dir = -1
		case dir == 1 && later, dir == -1 && earlier:
		default:
			var msg string
			switch dir {
			case 1:
				msg = fmt.Sprintf("they get later up to stop %d (%s), then stop %d (%s) is at %s, before %s.", a.st.Number, a.st.Name, b.st.Number, b.st.Name, b.first, a.last)
			case -1:
				msg = fmt.Sprintf("they get earlier up to stop %d (%s), then stop %d (%s) is at %s, after %s.", a.st.Number, a.st.Name, b.st.Number, b.st.Name, b.last, a.first)
			default:
				msg = fmt.Sprintf("stop %d (%s), %s to %s, overlaps stop %d (%s), %s to %s.", b.st.Number, b.st.Name, b.first, b.last, a.st.Number, a.st.Name, a.first, a.last)
			}
			return crud.FieldErrors{{Field: "dropArrival", Code: "out_of_order", Message: "Drop times must run one way along the route: " + msg}}
		}
	}
	return nil
}

var spec = resource.Spec[RouteStop, Input]{
	Table: "transport_route_stops", Action: "transport_route_stops", ResourceType: "transport_route_stop",
	Columns: columns, Scan: scan, ID: func(x RouteStop) string { return x.ID },
	WriteColumns: []string{"route_id", "stop_id", "stop_number", "stop_type", "pickup_arrival", "pickup_departure", "drop_arrival", "drop_departure", "distance_from_previous_meters", "remarks", "status"},
	Args: func(in Input) []any {
		return []any{in.RouteID, in.StopID, in.StopNumber, in.StopType, in.PickupArrival, in.PickupDeparture, in.DropArrival, in.DropDeparture, in.DistanceFromPreviousMeters, in.Remarks, in.Status}
	},
	SearchColumns: []string{"remarks", "(SELECT r.name " + routeOf + ")", "(SELECT s.name " + stopOf + ")", "(SELECT s.code " + stopOf + ")"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// The stop is share-locked so it cannot be deleted while this write is in flight (its delete takes FOR UPDATE).
	Check: func(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM transport_stops WHERE id::text = $1 AND deleted_at IS NULL FOR SHARE`, in.StopID).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "stopId", Code: "not_found", Message: "This stop does not exist."}}
		}
		return err
	},
	Constraints: map[string]crud.FieldError{
		"transport_route_stops_route_stop_uq":           {Field: "stopId", Code: "duplicate", Message: "This stop is already on this route."},
		"transport_route_stops_tenant_id_route_id_fkey": {Field: "routeId", Code: "not_found", Message: "This route does not exist."},
		"transport_route_stops_tenant_id_stop_id_fkey":  {Field: "stopId", Code: "not_found", Message: "This stop does not exist."},
	},
}

// Service reads and writes route stops.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[RouteStop, Input] {
	return resource.Store[RouteStop, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of route stops.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[RouteStop], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"route_id::text", f.RouteID}, {"stop_id::text", f.StopID}, {"stop_type", f.StopType}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one route stop.
func (s Service) Get(ctx context.Context, id string) (RouteStop, error) {
	return s.store().Get(ctx, id)
}

// Create adds a stop to a route at the number asked for (0: at the end); the stops from that number on move down one.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (RouteStop, error) {
	in, err := Normalise(in)
	if err != nil {
		return RouteStop{}, err
	}
	var out RouteStop
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		n, err := lockRoute(ctx, tx, in.RouteID, true)
		if err != nil {
			return err
		}
		pos, err := place(in.StopNumber, n+1)
		if err != nil {
			return err
		}
		if err := shift(ctx, tx, in.RouteID, pos, n, 1); err != nil {
			return err
		}
		in.StopNumber = pos
		if out, err = s.store().CreateIn(ctx, tx, a, in); err != nil {
			return err
		}
		return checkTimes(ctx, tx, in.RouteID)
	})
	return out, err
}

// Update replaces a route stop's fields. A new stop number moves it, and the stops between its old and new place
// move one place to make room. The route cannot change.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (RouteStop, error) {
	in, err := Normalise(in)
	if err != nil {
		return RouteStop{}, err
	}
	var out RouteStop
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		routeID, old, n, err := s.locked(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.RouteID != routeID {
			return crud.FieldErrors{{Field: "routeId", Code: "fixed", Message: "A stop cannot move to another route. Remove it here and add it to the other route."}}
		}
		pos, err := place(in.StopNumber, n)
		if err != nil {
			return err
		}
		switch {
		case pos > old:
			err = shift(ctx, tx, routeID, old+1, pos, -1)
		case pos < old:
			err = shift(ctx, tx, routeID, pos, old-1, 1)
		}
		if err != nil {
			return err
		}
		in.StopNumber = pos
		if out, err = s.store().UpdateIn(ctx, tx, a, id, in); err != nil {
			return err
		}
		return checkTimes(ctx, tx, routeID)
	})
	return out, err
}

// Delete soft-deletes a route stop and closes the gap: the stops after it move up one.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		routeID, old, n, err := s.locked(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.store().DeleteIn(ctx, tx, a, id); err != nil {
			return err
		}
		return shift(ctx, tx, routeID, old+1, n, -1)
	})
}

// locked finds a route stop's route, locks the route, and then reads the stop's number and the route's stop count,
// which cannot change while the lock is held. The route of a route stop never changes, so reading it before the lock
// is safe.
func (s Service) locked(ctx context.Context, tx pgx.Tx, id string) (routeID string, number, count int, err error) {
	if err = tx.QueryRow(ctx, `SELECT route_id::text FROM transport_route_stops WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&routeID); err != nil {
		return "", 0, 0, notFound(err)
	}
	if count, err = lockRoute(ctx, tx, routeID, false); err != nil {
		return "", 0, 0, err
	}
	err = tx.QueryRow(ctx, `SELECT stop_number FROM transport_route_stops WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&number)
	return routeID, number, count, notFound(err)
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// lockRoute takes the route's row lock and returns how many stops it has. live: the route must not be deleted.
func lockRoute(ctx context.Context, tx pgx.Tx, routeID string, live bool) (int, error) {
	var deleted bool
	err := tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM transport_routes WHERE id::text = $1 FOR UPDATE`, routeID).Scan(&deleted)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && deleted && live) {
		return 0, crud.FieldErrors{{Field: "routeId", Code: "not_found", Message: "This route does not exist."}}
	}
	if err != nil {
		return 0, err
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM transport_route_stops WHERE route_id::text = $1 AND deleted_at IS NULL`, routeID).Scan(&n)
	return n, err
}

// place turns the number asked for into a position from 1 to last; 0 means last.
func place(asked, last int) (int, error) {
	if asked == 0 {
		asked = last
	}
	if last > MaxStops {
		return 0, crud.FieldErrors{{Field: "stopNumber", Code: "too_many", Message: fmt.Sprintf("A route can have at most %d stops.", MaxStops)}}
	}
	if asked < 1 || asked > last {
		return 0, crud.FieldErrors{{Field: "stopNumber", Code: "out_of_range", Message: fmt.Sprintf("Choose a stop number from 1 to %d, or 0 for the end.", last)}}
	}
	return asked, nil
}

// shift moves the route's stops numbered from..to by delta (+1 or -1). The number constraint is checked at commit.
func shift(ctx context.Context, tx pgx.Tx, routeID string, from, to, delta int) error {
	if from > to {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE transport_route_stops SET stop_number = stop_number + $4
		WHERE route_id::text = $1 AND deleted_at IS NULL AND stop_number BETWEEN $2 AND $3`, routeID, from, to, delta)
	return err
}

// checkTimes reads the route's active stops in order and applies TimesInOrder.
func checkTimes(ctx context.Context, tx pgx.Tx, routeID string) error {
	rows, err := tx.Query(ctx, `SELECT stop_number, (SELECT s.name `+stopOf+`), pickup_arrival, pickup_departure, drop_arrival, drop_departure
		FROM transport_route_stops WHERE route_id::text = $1 AND deleted_at IS NULL AND status = 'active' ORDER BY stop_number`, routeID)
	if err != nil {
		return err
	}
	stops, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Timing, error) {
		var t Timing
		err := r.Scan(&t.Number, &t.Name, &t.PickupArrival, &t.PickupDeparture, &t.DropArrival, &t.DropDeparture)
		return t, err
	})
	if err != nil {
		return err
	}
	return TimesInOrder(stops)
}
