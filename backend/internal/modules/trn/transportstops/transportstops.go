// Package transportstops implements TRN-13 Transport Stops: the places where a school vehicle picks up and drops
// students. Which routes serve a stop is a separate mapping (TRN-19).
package transportstops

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

// ErrNotFound is returned when the stop does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Stop is a transport stop as the API shows it.
type Stop struct {
	ID          string    `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Zone        *string   `json:"zone"`
	Landmark    *string   `json:"landmark"`
	Latitude    *float64  `json:"latitude"`
	Longitude   *float64  `json:"longitude"`
	Description *string   `json:"description"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name                  string
	Zone, Landmark, Description *string
	Latitude, Longitude         *float64
	Status                      string
}

// Filter narrows a list. Zone matches whole, ignoring case.
type Filter struct{ Zone, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "zone": "lower(zone)", "createdAt": "created_at"}

// DefaultSort lists by name.
const DefaultSort = "name"

const columns = `id::text, code, name, zone, landmark, latitude::float8, longitude::float8, description, status, created_at, updated_at`

func scan(r resource.Scanner) (Stop, error) {
	var s Stop
	err := r.Scan(&s.ID, &s.Code, &s.Name, &s.Zone, &s.Landmark, &s.Latitude, &s.Longitude, &s.Description, &s.Status, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

// Normalise trims, defaults and validates. Latitude and longitude are set together or not at all.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name)
	in.Zone, in.Landmark, in.Description = crud.TrimPtr(in.Zone), crud.TrimPtr(in.Landmark), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Optional("zone", "zone", in.Zone, 100)
	errs.Optional("landmark", "landmark", in.Landmark, 200)
	if (in.Latitude == nil) != (in.Longitude == nil) {
		errs.Add("longitude", "incomplete_position", "Enter both latitude and longitude, or neither.")
	}
	if in.Latitude != nil && (*in.Latitude < -90 || *in.Latitude > 90) {
		errs.Add("latitude", "out_of_range", "Latitude must be between -90 and 90.")
	}
	if in.Longitude != nil && (*in.Longitude < -180 || *in.Longitude > 180) {
		errs.Add("longitude", "out_of_range", "Longitude must be between -180 and 180.")
	}
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Stop, Input]{
	Table: "transport_stops", Action: "transport_stops", ResourceType: "transport_stop",
	Columns: columns, Scan: scan, ID: func(s Stop) string { return s.ID },
	WriteColumns: []string{"code", "name", "zone", "landmark", "latitude", "longitude", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.Zone, in.Landmark, in.Latitude, in.Longitude, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name", "zone", "landmark"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// Writers of a route stop share-lock the stop row, and the delete locks it for update, so this count cannot miss one.
	// Transport fee rates that point at the stop lock it for share while they are written (A-32).
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		if err := refs.Used(ctx, tx, id, `SELECT count(*) FROM transport_route_stops WHERE stop_id::text = $1 AND deleted_at IS NULL`,
			"This stop is on a route. Remove it from the route first."); err != nil {
			return err
		}
		return refs.Used(ctx, tx, id, `SELECT count(*) FROM transport_fee_rates WHERE stop_id::text = $1 AND deleted_at IS NULL`,
			"A transport fee rate applies to this stop. Change or remove the rate first.")
	},
	Constraints: map[string]crud.FieldError{
		"transport_stops_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another stop already uses this code."},
	},
}

// Service reads and writes transport stops.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Stop, Input] {
	return resource.Store[Stop, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of stops.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Stop], error) {
	var conds []resource.Cond
	if z := strings.TrimSpace(f.Zone); z != "" {
		conds = append(conds, resource.Cond{SQL: "lower(zone) = lower(?)", Args: []any{z}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one stop.
func (s Service) Get(ctx context.Context, id string) (Stop, error) { return s.store().Get(ctx, id) }

// Create adds a stop.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Stop, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a stop's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Stop, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a stop that no route uses.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
