// Package feeschedules implements FEE-13 Fee Schedules: a billing period of an academic year (Term 1, April), its due
// date and the fee types billed in it.
package feeschedules

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feelinks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the schedule does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

var link = feelinks.Link{Table: "fee_schedule_fee_types", OwnerCol: "schedule_id", OwnerTable: "fee_schedules"}

// Schedule is a fee schedule as the API shows it.
type Schedule struct {
	ID        string             `json:"id"`
	YearID    string             `json:"yearId"`
	YearName  string             `json:"yearName"`
	Name      string             `json:"name"`
	StartDate string             `json:"startDate"`
	EndDate   string             `json:"endDate"`
	DueDate   string             `json:"dueDate"`
	FeeTypes  []feelinks.FeeType `json:"feeTypes"`
	Status    string             `json:"status"`
	CreatedAt time.Time          `json:"createdAt"`
	UpdatedAt time.Time          `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	YearID, Name, StartDate, EndDate, DueDate string
	FeeTypeIDs                                []string
	Status                                    string
}

// Filter narrows a list.
type Filter struct{ YearID, FeeTypeID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"name": "name", "startDate": "start_date", "dueDate": "due_date", "createdAt": "created_at"}

// DefaultSort lists in date order.
const DefaultSort = "startDate"

var columns = `id::text, year_id::text, (SELECT y.name FROM academic_years y WHERE y.tenant_id = fee_schedules.tenant_id AND y.id = fee_schedules.year_id),
	name, start_date::text, end_date::text, due_date::text, ` + link.Column() + `, status, created_at, updated_at`

func scan(r resource.Scanner) (Schedule, error) {
	var s Schedule
	var types []byte
	if err := r.Scan(&s.ID, &s.YearID, &s.YearName, &s.Name, &s.StartDate, &s.EndDate, &s.DueDate, &types, &s.Status, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return s, err
	}
	var err error
	s.FeeTypes, err = feelinks.Decode(types)
	return s, err
}

func date(errs *crud.FieldErrors, field, label, v string) bool {
	if _, err := time.Parse("2006-01-02", v); err != nil {
		errs.Add(field, "invalid_date", "Enter the "+label+" as YYYY-MM-DD.")
		return false
	}
	return true
}

// Normalise trims, defaults and validates one schedule on its own.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.YearID, in.Name = strings.TrimSpace(in.YearID), strings.TrimSpace(in.Name)
	in.StartDate, in.EndDate, in.DueDate = strings.TrimSpace(in.StartDate), strings.TrimSpace(in.EndDate), strings.TrimSpace(in.DueDate)
	if in.Status == "" {
		in.Status = "active"
	}
	if in.YearID == "" {
		errs.Add("yearId", "required", "Choose an academic year.")
	}
	errs.Required("name", "a name", in.Name, 100)
	ok := date(&errs, "startDate", "start date", in.StartDate)
	ok = date(&errs, "endDate", "end date", in.EndDate) && ok
	ok = date(&errs, "dueDate", "due date", in.DueDate) && ok
	if ok {
		if in.EndDate < in.StartDate {
			errs.Add("endDate", "before_start", "The end date cannot be before the start date.")
		} else if in.DueDate < in.StartDate || in.DueDate > in.EndDate {
			errs.Add("dueDate", "outside_period", "The due date must be between the start and end dates.")
		}
	}
	in.FeeTypeIDs = feelinks.Clean(&errs, in.FeeTypeIDs)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Schedule, Input]{
	Table: "fee_schedules", Action: "fee_schedules", ResourceType: "fee_schedule",
	Columns: columns, Scan: scan, ID: func(s Schedule) string { return s.ID },
	WriteColumns: []string{"year_id", "name", "start_date", "end_date", "due_date", "status"},
	Args: func(in Input) []any {
		return []any{in.YearID, in.Name, in.StartDate, in.EndDate, in.DueDate, in.Status}
	},
	SearchColumns: []string{"name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		start, end, err := yearcheck.Dates(ctx, tx, in.YearID)
		if err != nil {
			return err
		}
		if in.StartDate < start || in.EndDate > end {
			return crud.FieldErrors{{Field: "startDate", Code: "outside_year", Message: "The period must be inside the academic year (" + start + " to " + end + ")."}}
		}
		return link.Check(ctx, tx, id, in.FeeTypeIDs)
	},
	// the fee types are saved with the record and audited on their own row (the record's snapshot is taken before)
	AfterWrite: func(ctx context.Context, tx pgx.Tx, a audit.Actor, id string, in Input) error {
		if err := link.Replace(ctx, tx, id, in.FeeTypeIDs); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "fee_schedules.fee_types", ResourceType: "fee_schedule", ResourceID: id, After: map[string]any{"feeTypeIds": in.FeeTypeIDs}})
	},
	Constraints: map[string]crud.FieldError{
		"fee_schedules_tenant_id_year_id_fkey": {Field: "yearId", Code: "not_found", Message: "This academic year does not exist."},
		"fee_schedules_dates_ck":               {Field: "dueDate", Code: "outside_period", Message: "The due date must be between the start and end dates."},
	},
}

// Service reads and writes fee schedules.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Schedule, Input] {
	return resource.Store[Schedule, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of schedules.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Schedule], error) {
	var conds []resource.Cond
	if f.YearID != "" {
		conds = append(conds, resource.Cond{SQL: "year_id::text = ?", Args: []any{f.YearID}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	if f.FeeTypeID != "" {
		conds = append(conds, resource.Cond{SQL: "EXISTS (SELECT 1 FROM fee_schedule_fee_types x WHERE x.schedule_id = fee_schedules.id AND x.fee_type_id::text = ?)", Args: []any{f.FeeTypeID}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one schedule.
func (s Service) Get(ctx context.Context, id string) (Schedule, error) { return s.store().Get(ctx, id) }

// Create adds a schedule with its fee types.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Schedule, error) {
	out, err := s.store().Create(ctx, a, in)
	if err != nil {
		return out, err
	}
	return s.Get(ctx, out.ID) // read again: the fee types are saved after the row
}

// Update replaces a schedule and its fee types.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Schedule, error) {
	if _, err := s.store().Update(ctx, a, id, in); err != nil {
		return Schedule{}, err
	}
	return s.Get(ctx, id)
}

// Delete soft-deletes a schedule.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
