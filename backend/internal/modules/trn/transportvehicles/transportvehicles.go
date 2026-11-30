// Package transportvehicles implements TRN-15 Transport Vehicles: the school's fleet, owned or hired. It holds no
// driver details (drivers are TRN-11); which vehicle runs a route is TRN-16. It records when the vehicle's documents
// expire (A-32) and reminds the Transport managers before they do (reminders.go).
package transportvehicles

import (
	"context"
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

// ErrNotFound is returned when the vehicle does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// VehicleTypes, FuelTypes and Statuses are the allowed choices.
var (
	VehicleTypes = []string{"bus", "mini_bus", "van", "auto", "car", "other"}
	FuelTypes    = []string{"diesel", "petrol", "cng", "lpg", "electric", "hybrid"}
	Statuses     = []string{"active", "under_maintenance", "inactive"}
	// DocumentStatuses is the state of a vehicle's documents, judged by the one that expires first.
	DocumentStatuses = []string{"valid", "expiring_soon", "expired"}
)

// SoonDays is how many days before an expiry date a document counts as expiring soon.
const SoonDays = 30

// Vehicle is a transport vehicle as the API shows it.
type Vehicle struct {
	ID                 string    `json:"id"`
	Code               string    `json:"code"`
	RegistrationNumber string    `json:"registrationNumber"`
	VehicleType        string    `json:"vehicleType"`
	Make               *string   `json:"make"`
	Model              *string   `json:"model"`
	Color              *string   `json:"color"`
	SeatingCapacity    int       `json:"seatingCapacity"`
	FuelType           *string   `json:"fuelType"`
	IsOwned            bool      `json:"isOwned"`
	FitnessExpiresOn   *string   `json:"fitnessExpiresOn"`
	PermitExpiresOn    *string   `json:"permitExpiresOn"`
	InsuranceExpiresOn *string   `json:"insuranceExpiresOn"`
	PucExpiresOn       *string   `json:"pucExpiresOn"`
	DocumentStatus     *string   `json:"documentStatus"`
	Description        *string   `json:"description"`
	Status             string    `json:"status"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. An empty FuelType means not recorded.
type Input struct {
	Code, RegistrationNumber, VehicleType string
	Make, Model, Color                    *string
	SeatingCapacity                       int
	FuelType                              string
	IsOwned                               bool
	// the last valid day of each document, YYYY-MM-DD, or nil when not recorded
	FitnessExpiresOn, PermitExpiresOn, InsuranceExpiresOn, PucExpiresOn *string
	Description                                                         *string
	Status                                                              string
}

// Filter narrows a list.
type Filter struct {
	VehicleType, FuelType, Status, DocumentStatus string
	IsOwned                                       *bool
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "registrationNumber": "registration_number", "vehicleType": "vehicle_type", "seatingCapacity": "seating_capacity", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

// documentStatusSQL judges the documents by the one that expires first (LEAST skips the dates not recorded), against
// today in India.
const documentStatusSQL = `(CASE WHEN LEAST(fitness_expires_on, permit_expires_on, insurance_expires_on, puc_expires_on) IS NULL THEN NULL
	WHEN LEAST(fitness_expires_on, permit_expires_on, insurance_expires_on, puc_expires_on) < (now() AT TIME ZONE 'Asia/Kolkata')::date THEN 'expired'
	WHEN LEAST(fitness_expires_on, permit_expires_on, insurance_expires_on, puc_expires_on) <= (now() AT TIME ZONE 'Asia/Kolkata')::date + 30 THEN 'expiring_soon'
	ELSE 'valid' END)`

const columns = `id::text, code, registration_number, vehicle_type, make, model, color, seating_capacity, fuel_type, is_owned,
	fitness_expires_on::text, permit_expires_on::text, insurance_expires_on::text, puc_expires_on::text, ` + documentStatusSQL + `,
	description, status, created_at, updated_at`

func scan(r resource.Scanner) (Vehicle, error) {
	var v Vehicle
	err := r.Scan(&v.ID, &v.Code, &v.RegistrationNumber, &v.VehicleType, &v.Make, &v.Model, &v.Color, &v.SeatingCapacity, &v.FuelType, &v.IsOwned,
		&v.FitnessExpiresOn, &v.PermitExpiresOn, &v.InsuranceExpiresOn, &v.PucExpiresOn, &v.DocumentStatus, &v.Description, &v.Status, &v.CreatedAt, &v.UpdatedAt)
	return v, err
}

var (
	spaces = regexp.MustCompile(`\s+`)
	// Indian plates vary (old state series, BH series, temporary numbers), so only the shape is checked: capitals,
	// digits, single spaces or hyphens inside, starting and ending with a letter or digit.
	plateRE = regexp.MustCompile(`^[A-Z0-9][A-Z0-9 -]{2,13}[A-Z0-9]$`)
	letter  = regexp.MustCompile(`[A-Z]`)
	digit   = regexp.MustCompile(`[0-9]`)
)

// NormalisePlate upper-cases a registration number and turns runs of white space into one space.
func NormalisePlate(s string) string {
	return spaces.ReplaceAllString(strings.ToUpper(strings.TrimSpace(s)), " ")
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.RegistrationNumber = strings.TrimSpace(in.Code), NormalisePlate(in.RegistrationNumber)
	in.Make, in.Model, in.Color, in.Description = crud.TrimPtr(in.Make), crud.TrimPtr(in.Model), crud.TrimPtr(in.Color), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	switch r := in.RegistrationNumber; {
	case r == "":
		errs.Add("registrationNumber", "required", "Enter the registration number.")
	case len(r) < 4 || len(r) > 15:
		errs.Add("registrationNumber", "invalid_registration", "A registration number has 4 to 15 characters.")
	case !plateRE.MatchString(r) || !letter.MatchString(r) || !digit.MatchString(r):
		errs.Add("registrationNumber", "invalid_registration", "Use letters, digits, spaces or hyphens, with at least one letter and one digit, for example MH 12 AB 1234.")
	}
	errs.Choice("vehicleType", in.VehicleType, VehicleTypes...)
	errs.Optional("make", "make", in.Make, 50)
	errs.Optional("model", "model", in.Model, 50)
	errs.Optional("color", "colour", in.Color, 30)
	errs.Range("seatingCapacity", "seating capacity", in.SeatingCapacity, 1, 100)
	if in.FuelType != "" {
		errs.Choice("fuelType", in.FuelType, FuelTypes...)
	}
	for _, d := range []struct {
		field string
		v     **string
	}{{"fitnessExpiresOn", &in.FitnessExpiresOn}, {"permitExpiresOn", &in.PermitExpiresOn}, {"insuranceExpiresOn", &in.InsuranceExpiresOn}, {"pucExpiresOn", &in.PucExpiresOn}} {
		if *d.v = crud.TrimPtr(*d.v); *d.v != nil {
			if _, err := time.Parse("2006-01-02", **d.v); err != nil {
				errs.Add(d.field, "invalid_date", "Enter the date as YYYY-MM-DD.")
			}
		}
	}
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, Statuses...)
	return in, errs.OrNil()
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

var spec = resource.Spec[Vehicle, Input]{
	Table: "transport_vehicles", Action: "transport_vehicles", ResourceType: "transport_vehicle",
	Columns: columns, Scan: scan, ID: func(v Vehicle) string { return v.ID },
	WriteColumns: []string{"code", "registration_number", "vehicle_type", "make", "model", "color", "seating_capacity", "fuel_type", "is_owned",
		"fitness_expires_on", "permit_expires_on", "insurance_expires_on", "puc_expires_on", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.RegistrationNumber, in.VehicleType, in.Make, in.Model, in.Color, in.SeatingCapacity, nullIfEmpty(in.FuelType), in.IsOwned,
			in.FitnessExpiresOn, in.PermitExpiresOn, in.InsuranceExpiresOn, in.PucExpiresOn, in.Description, in.Status}
	},
	// the plate is also matched without its spaces and hyphens, so "MH12AB" finds "MH 12 AB 1234"
	SearchColumns: []string{"code", "registration_number", `regexp_replace(registration_number, '[ -]', '', 'g')`, "make", "model"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// Assignments to routes lock the vehicle row for update while they are written, so this count cannot miss one.
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		return refs.Used(ctx, tx, id, `SELECT count(*) FROM transport_route_vehicles WHERE vehicle_id::text = $1 AND deleted_at IS NULL`,
			"This vehicle is assigned to a route. Remove the assignment first.")
	},
	Constraints: map[string]crud.FieldError{
		"transport_vehicles_tenant_code_uq":         {Field: "code", Code: "duplicate", Message: "Another vehicle already uses this code."},
		"transport_vehicles_tenant_registration_uq": {Field: "registrationNumber", Code: "duplicate", Message: "Another vehicle already has this registration number."},
	},
}

// Service reads and writes transport vehicles.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Vehicle, Input] {
	return resource.Store[Vehicle, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of vehicles.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Vehicle], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"vehicle_type", f.VehicleType}, {"fuel_type", f.FuelType}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	if f.DocumentStatus != "" {
		conds = append(conds, resource.Cond{SQL: documentStatusSQL + " = ?", Args: []any{f.DocumentStatus}})
	}
	if f.IsOwned != nil {
		conds = append(conds, resource.Cond{SQL: "is_owned = ?", Args: []any{*f.IsOwned}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one vehicle.
func (s Service) Get(ctx context.Context, id string) (Vehicle, error) { return s.store().Get(ctx, id) }

// Create adds a vehicle.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Vehicle, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a vehicle's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Vehicle, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a vehicle that no route assignment uses.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
