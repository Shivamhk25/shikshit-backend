// Package transportroutes implements TRN-14 Transport Routes: a named run from an origin to a destination, with the
// trips it makes, its approximate length and the time per trip. The stops along it (TRN-19) and the vehicle that runs
// it (TRN-16) are separate mappings.
package transportroutes

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the route does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Runs are the trips a route can make: the morning pickup, the drop after school, or both.
var Runs = []string{"pickup", "drop", "both"}

// Route is a transport route as the API shows it.
type Route struct {
	ID               string    `json:"id"`
	Code             string    `json:"code"`
	Name             string    `json:"name"`
	Runs             string    `json:"runs"`
	Origin           string    `json:"origin"`
	Destination      string    `json:"destination"`
	DistanceMeters   int       `json:"distanceMeters"`
	EstimatedMinutes int       `json:"estimatedMinutes"`
	Shift            *string   `json:"shift"`
	Description      *string   `json:"description"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name, Runs, Origin, Destination string
	DistanceMeters, EstimatedMinutes      int
	Shift, Description                    *string
	Status                                string
}

// Filter narrows a list.
type Filter struct{ Runs, Shift, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "runs": "runs", "distanceMeters": "distance_meters", "estimatedMinutes": "estimated_minutes", "createdAt": "created_at"}

// DefaultSort lists by name.
const DefaultSort = "name"

const columns = `id::text, code, name, runs, origin, destination, distance_meters, estimated_minutes, shift, description, status, created_at, updated_at`

func scan(r resource.Scanner) (Route, error) {
	var x Route
	err := r.Scan(&x.ID, &x.Code, &x.Name, &x.Runs, &x.Origin, &x.Destination, &x.DistanceMeters, &x.EstimatedMinutes, &x.Shift, &x.Description, &x.Status, &x.CreatedAt, &x.UpdatedAt)
	return x, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name)
	in.Origin, in.Destination, in.Description = strings.TrimSpace(in.Origin), strings.TrimSpace(in.Destination), crud.TrimPtr(in.Description)
	in.Shift = crud.TrimPtr(in.Shift)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Choice("runs", in.Runs, Runs...)
	errs.Required("origin", "where the route starts", in.Origin, 200)
	errs.Required("destination", "where the route ends", in.Destination, 200)
	errs.Range("distanceMeters", "distance", in.DistanceMeters, 1, 500000)
	errs.Range("estimatedMinutes", "estimated duration", in.EstimatedMinutes, 1, 600)
	errs.Optional("shift", "shift", in.Shift, 30)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Route, Input]{
	Table: "transport_routes", Action: "transport_routes", ResourceType: "transport_route",
	Columns: columns, Scan: scan, ID: func(x Route) string { return x.ID },
	WriteColumns: []string{"code", "name", "runs", "origin", "destination", "distance_meters", "estimated_minutes", "shift", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.Runs, in.Origin, in.Destination, in.DistanceMeters, in.EstimatedMinutes, in.Shift, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name", "origin", "destination", "shift"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// Writers of a route's stops and vehicles lock the route row first, and the delete locks it for update, so this count
	// cannot miss one.
	// Transport fee rates that point at the route lock it for share while they are written (A-32).
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		if err := refs.Used(ctx, tx, id, `SELECT (SELECT count(*) FROM transport_route_stops WHERE route_id::text = $1 AND deleted_at IS NULL)
			+ (SELECT count(*) FROM transport_route_vehicles WHERE route_id::text = $1 AND deleted_at IS NULL)`,
			"Stops or vehicles are still on this route. Remove them first."); err != nil {
			return err
		}
		return refs.Used(ctx, tx, id, `SELECT count(*) FROM transport_fee_rates WHERE route_id::text = $1 AND deleted_at IS NULL`,
			"A transport fee rate applies to this route. Change or remove the rate first.")
	},
	Constraints: map[string]crud.FieldError{
		"transport_routes_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another route already uses this code."},
	},
}

// Service reads and writes transport routes.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Route, Input] {
	return resource.Store[Route, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of routes.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Route], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"runs", f.Runs}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	if sh := strings.TrimSpace(f.Shift); sh != "" {
		conds = append(conds, resource.Cond{SQL: "lower(shift) = lower(?)", Args: []any{sh}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one route.
func (s Service) Get(ctx context.Context, id string) (Route, error) { return s.store().Get(ctx, id) }

// Create adds a route.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Route, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a route's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Route, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a route that has no stops or vehicles left.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
