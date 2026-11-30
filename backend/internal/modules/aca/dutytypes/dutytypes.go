// Package dutytypes implements ACA-25 Duty Types: the kinds of duty a school hands to its staff (gate duty, lunch
// supervision, invigilation). Duty rosters (ACA-09) and duty assignments (ACA-19) point at a type; the checks they
// share (a usable type, a start and end time) live here.
package dutytypes

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the duty type does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// StaffTypes are who a duty is for.
var StaffTypes = []string{"teaching", "non_teaching", "any"}

// DutyType is a duty type as the API shows it.
type DutyType struct {
	ID              string    `json:"id"`
	Code            string    `json:"code"`
	Name            string    `json:"name"`
	StaffType       string    `json:"staffType"`
	StartTime       *string   `json:"startTime"`
	EndTime         *string   `json:"endTime"`
	StaffNeeded     int       `json:"staffNeeded"`
	NeedsFreePeriod bool      `json:"needsFreePeriod"`
	DisplayOrder    int       `json:"displayOrder"`
	Description     *string   `json:"description"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name, StaffType string
	StartTime, EndTime    *string
	StaffNeeded           int
	NeedsFreePeriod       bool
	DisplayOrder          int
	Description           *string
	Status                string
}

// Filter narrows a list.
type Filter struct{ StaffType, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "staffType": "staff_type", "startTime": "start_time", "displayOrder": "display_order", "createdAt": "created_at"}

// DefaultSort lists in the school's order, then by name.
const DefaultSort = "displayOrder,name"

const columns = `id::text, code, name, staff_type, start_time, end_time, staff_needed, needs_free_period, display_order, description, status, created_at, updated_at`

func scan(r resource.Scanner) (DutyType, error) {
	var d DutyType
	err := r.Scan(&d.ID, &d.Code, &d.Name, &d.StaffType, &d.StartTime, &d.EndTime, &d.StaffNeeded, &d.NeedsFreePeriod, &d.DisplayOrder, &d.Description, &d.Status, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

var timeRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// CheckTimes validates an optional start and end time of day: 24-hour HH:MM, both or neither, the end after the start.
// Rosters and assignments use the same rule.
func CheckTimes(errs *crud.FieldErrors, start, end *string) {
	okStart := start == nil || timeRE.MatchString(*start)
	okEnd := end == nil || timeRE.MatchString(*end)
	if !okStart {
		errs.Add("startTime", "invalid_time", "Use a 24-hour time like 08:30.")
	}
	if !okEnd {
		errs.Add("endTime", "invalid_time", "Use a 24-hour time like 08:30.")
	}
	switch {
	case (start == nil) != (end == nil):
		errs.Add("endTime", "incomplete_times", "Enter both the start and the end time, or neither.")
	case okStart && okEnd && start != nil && *end <= *start:
		errs.Add("endTime", "before_start", "The end time must be after the start time.")
	}
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name)
	in.StartTime, in.EndTime, in.Description = crud.TrimPtr(in.StartTime), crud.TrimPtr(in.EndTime), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Choice("staffType", in.StaffType, StaffTypes...)
	CheckTimes(&errs, in.StartTime, in.EndTime)
	errs.Range("staffNeeded", "staff needed", in.StaffNeeded, 1, 100)
	errs.Range("displayOrder", "display order", in.DisplayOrder, 0, 100000)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

// dependants are the records that point at a duty type, as count queries taking the type's id as $1. A type any of
// them still uses cannot be deleted: rosters (ACA-09) and assignments (ACA-19).
var dependants = []string{
	`SELECT count(*) FROM duty_rosters WHERE duty_type_id::text = $1 AND deleted_at IS NULL`,
	`SELECT count(*) FROM duty_assignments WHERE duty_type_id::text = $1 AND deleted_at IS NULL`,
}

// Usable adds a field error unless the duty type exists in this institute and is active. An inactive type is still
// accepted when the record already uses it (keep), so other fields of an old record can be edited. It must run inside
// the write transaction.
func Usable(ctx context.Context, tx pgx.Tx, fe *crud.FieldErrors, field, id string, keep bool) error {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM duty_types WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fe.Add(field, "not_found", "This duty type does not exist.")
	case err != nil:
		return err
	case status != "active" && !keep:
		fe.Add(field, "inactive", "This duty type is inactive. Choose an active one.")
	}
	return nil
}

// StaffMatches adds a field error when the person's staff type (users.staff_type) does not fit the duty type: a duty for
// teaching staff takes a teaching or not-yet-typed person, one for non-teaching staff a non-teaching or not-yet-typed
// person, and "any" takes everyone (founder answer 2026-11-30). A missing duty type or person is left to the other
// checks. Duty assignments check it when the person or the type is newly set; rosters check each person on their list.
//
// "Needs a free period" (duty_types.needs_free_period) is stored but NOT enforced here: it needs the class timetable,
// which does not exist yet. It is to be enforced when the timetable items (ACA-03, ACA-04) land.
func StaffMatches(ctx context.Context, tx pgx.Tx, fe *crud.FieldErrors, field, dutyTypeID, staffUserID string) error {
	var need string
	var have *string
	var name string
	err := tx.QueryRow(ctx, `SELECT t.staff_type, u.staff_type, u.display_name FROM duty_types t, users u
		WHERE t.id::text = $1 AND t.deleted_at IS NULL AND u.id::text = $2 AND u.deleted_at IS NULL`, dutyTypeID, staffUserID).Scan(&need, &have, &name)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	case need != "any" && have != nil && *have != need:
		label := map[string]string{"teaching": "teaching", "non_teaching": "non-teaching"}
		fe.Add(field, "staff_type_mismatch", name+" is "+label[*have]+" staff, but this duty is for "+label[need]+" staff.")
	}
	return nil
}

var spec = resource.Spec[DutyType, Input]{
	Table: "duty_types", Action: "duty_types", ResourceType: "duty_type",
	Columns: columns, Scan: scan, ID: func(d DutyType) string { return d.ID },
	WriteColumns: []string{"code", "name", "staff_type", "start_time", "end_time", "staff_needed", "needs_free_period", "display_order", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.StaffType, in.StartTime, in.EndTime, in.StaffNeeded, in.NeedsFreePeriod, in.DisplayOrder, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// a type a roster or an assignment still uses cannot be deleted; make it inactive instead
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		for _, q := range dependants {
			var n int
			if err := tx.QueryRow(ctx, q, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return resource.InUseError{Message: "A duty roster or a duty assignment still uses this duty type. Remove it there or make the type inactive."}
			}
		}
		return nil
	},
	Constraints: map[string]crud.FieldError{
		"duty_types_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another duty type already uses this code."},
		"duty_types_times_ck":       {Field: "endTime", Code: "before_start", Message: "The end time must be after the start time."},
	},
}

// Service reads and writes duty types.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[DutyType, Input] {
	return resource.Store[DutyType, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of duty types.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[DutyType], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"staff_type", f.StaffType}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one duty type.
func (s Service) Get(ctx context.Context, id string) (DutyType, error) { return s.store().Get(ctx, id) }

// Create adds a duty type.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (DutyType, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a duty type's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (DutyType, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a duty type.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
