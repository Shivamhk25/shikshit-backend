// Package studentfeeelections implements FEE-05 Student Fee Elections: a student opting in to an optional fee type for
// one academic year. Fee collection bills an optional fee type only to students with an active election (FEE-01).
package studentfeeelections

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the election does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Election is a student fee election as the API shows it.
type Election struct {
	ID               string    `json:"id"`
	StudentID        string    `json:"studentId"`
	RegistrationCode string    `json:"registrationCode"`
	StudentName      string    `json:"studentName"`
	FeeTypeID        string    `json:"feeTypeId"`
	FeeTypeCode      string    `json:"feeTypeCode"`
	FeeTypeName      string    `json:"feeTypeName"`
	YearID           string    `json:"yearId"`
	YearName         string    `json:"yearName"`
	ScheduleID       *string   `json:"scheduleId"`
	ScheduleName     *string   `json:"scheduleName"`
	ElectedOn        string    `json:"electedOn"`
	Note             *string   `json:"note"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	StudentID, FeeTypeID, YearID, ElectedOn string
	ScheduleID, Note                        *string
	Status                                  string
}

// Filter narrows a list.
type Filter struct{ StudentID, FeeTypeID, YearID, ScheduleID, Status string }

const t = "student_fee_elections"

func sub(table, col, key string) string {
	return "(SELECT x." + col + " FROM " + table + " x WHERE x.tenant_id = " + t + ".tenant_id AND x.id = " + t + "." + key + ")"
}

var (
	studentName = "(SELECT btrim(x.first_name || ' ' || COALESCE(x.last_name, '')) FROM students x WHERE x.tenant_id = " + t + ".tenant_id AND x.id = " + t + ".student_id)"
	feeTypeName = sub("fee_types", "name", "fee_type_id")
)

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"studentName": studentName, "feeTypeName": feeTypeName, "electedOn": "elected_on", "createdAt": "created_at"}

// DefaultSort lists by student.
const DefaultSort = "studentName"

var columns = `id::text, student_id::text, ` + sub("students", "registration_code", "student_id") + `, ` + studentName + `,
	fee_type_id::text, ` + sub("fee_types", "code", "fee_type_id") + `, ` + feeTypeName + `,
	year_id::text, ` + sub("academic_years", "name", "year_id") + `, schedule_id::text, ` + sub("fee_schedules", "name", "schedule_id") + `,
	elected_on::text, note, status, created_at, updated_at`

func scan(r resource.Scanner) (Election, error) {
	var e Election
	err := r.Scan(&e.ID, &e.StudentID, &e.RegistrationCode, &e.StudentName, &e.FeeTypeID, &e.FeeTypeCode, &e.FeeTypeName,
		&e.YearID, &e.YearName, &e.ScheduleID, &e.ScheduleName, &e.ElectedOn, &e.Note, &e.Status, &e.CreatedAt, &e.UpdatedAt)
	return e, err
}

// Normalise trims, defaults and validates one election on its own.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.StudentID, in.FeeTypeID, in.YearID, in.ElectedOn = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.FeeTypeID), strings.TrimSpace(in.YearID), strings.TrimSpace(in.ElectedOn)
	in.Note, in.ScheduleID = crud.TrimPtr(in.Note), crud.TrimPtr(in.ScheduleID)
	if in.Status == "" {
		in.Status = "active"
	}
	if in.StudentID == "" {
		errs.Add("studentId", "required", "Choose a student.")
	}
	if in.FeeTypeID == "" {
		errs.Add("feeTypeId", "required", "Choose a fee type.")
	}
	if in.YearID == "" {
		errs.Add("yearId", "required", "Choose an academic year.")
	}
	if _, err := time.Parse("2006-01-02", in.ElectedOn); err != nil {
		errs.Add("electedOn", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	errs.Optional("note", "note", in.Note, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Election, Input]{
	Table: t, Action: "student_fee_elections", ResourceType: "student_fee_election",
	Columns: columns, Scan: scan, ID: func(e Election) string { return e.ID },
	WriteColumns: []string{"student_id", "fee_type_id", "year_id", "schedule_id", "elected_on", "note", "status"},
	Args: func(in Input) []any {
		return []any{in.StudentID, in.FeeTypeID, in.YearID, in.ScheduleID, in.ElectedOn, in.Note, in.Status}
	},
	SearchColumns: []string{sub("students", "registration_code", "student_id"), studentName, feeTypeName},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"student_fee_elections_once_uq":                    {Field: "feeTypeId", Code: "duplicate", Message: "This student has already opted in to this fee type for this year."},
		"student_fee_elections_once_schedule_uq":           {Field: "feeTypeId", Code: "duplicate", Message: "This student has already opted in to this fee type for this fee schedule."},
		"student_fee_elections_schedule_fk":                {Field: "scheduleId", Code: "not_found", Message: "This fee schedule does not exist."},
		"student_fee_elections_tenant_id_student_id_fkey":  {Field: "studentId", Code: "not_found", Message: "This student does not exist."},
		"student_fee_elections_tenant_id_fee_type_id_fkey": {Field: "feeTypeId", Code: "not_found", Message: "This fee type does not exist."},
		"student_fee_elections_tenant_id_year_id_fkey":     {Field: "yearId", Code: "not_found", Message: "This academic year does not exist."},
	},
}

// check makes sure the student exists and the fee type is an optional one. A fee type that has since become
// inactive or stopped being optional may stay on an election that already uses it, so the record can still be edited.
func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM students WHERE id::text = $1 AND deleted_at IS NULL`, in.StudentID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return crud.FieldErrors{{Field: "studentId", Code: "not_found", Message: "This student does not exist."}}
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM academic_years WHERE id::text = $1 AND deleted_at IS NULL`, in.YearID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return crud.FieldErrors{{Field: "yearId", Code: "not_found", Message: "This academic year does not exist."}}
	}
	if err := checkSchedule(ctx, tx, in); err != nil {
		return err
	}
	var appl, status string
	var same bool
	err := tx.QueryRow(ctx, `SELECT applicability, status, EXISTS (SELECT 1 FROM student_fee_elections WHERE id::text = $2 AND fee_type_id = fee_types.id)
		FROM fee_types WHERE id::text = $1 AND deleted_at IS NULL`, in.FeeTypeID, id).Scan(&appl, &status, &same)
	if errors.Is(err, pgx.ErrNoRows) {
		return crud.FieldErrors{{Field: "feeTypeId", Code: "not_found", Message: "This fee type does not exist."}}
	}
	if err != nil {
		return err
	}
	if same {
		return nil
	}
	if status != "active" {
		return crud.FieldErrors{{Field: "feeTypeId", Code: "inactive", Message: "This fee type is inactive."}}
	}
	if appl != "optional" {
		return crud.FieldErrors{{Field: "feeTypeId", Code: "not_optional", Message: "Only optional fee types can be opted in to. This one is billed by its applicability."}}
	}
	return nil
}

// checkSchedule applies the school's election scope: per year, an election names no schedule; per schedule, it names
// one schedule of its year that bills the fee type.
func checkSchedule(ctx context.Context, tx pgx.Tx, in Input) error {
	scope, err := scopeOf(ctx, tx)
	if err != nil {
		return err
	}
	if scope == ScopeYear {
		if in.ScheduleID != nil {
			return crud.FieldErrors{{Field: "scheduleId", Code: "not_allowed", Message: "This school records elections per academic year: leave the fee schedule out."}}
		}
		return nil
	}
	if in.ScheduleID == nil {
		return crud.FieldErrors{{Field: "scheduleId", Code: "required", Message: "This school records elections per fee schedule: choose one."}}
	}
	var sameYear, bills bool
	err = tx.QueryRow(ctx, `SELECT s.year_id::text = $2, EXISTS (SELECT 1 FROM fee_schedule_fee_types x WHERE x.tenant_id = s.tenant_id AND x.schedule_id = s.id AND x.fee_type_id::text = $3)
		FROM fee_schedules s WHERE s.id::text = $1 AND s.deleted_at IS NULL`, *in.ScheduleID, in.YearID, in.FeeTypeID).Scan(&sameYear, &bills)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return crud.FieldErrors{{Field: "scheduleId", Code: "not_found", Message: "This fee schedule does not exist."}}
	case err != nil:
		return err
	case !sameYear:
		return crud.FieldErrors{{Field: "scheduleId", Code: "other_year", Message: "This fee schedule belongs to another academic year."}}
	case !bills:
		return crud.FieldErrors{{Field: "scheduleId", Code: "not_in_schedule", Message: "This fee schedule does not bill that fee type."}}
	}
	return nil
}

// Service reads and writes student fee elections.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Election, Input] {
	return resource.Store[Election, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of elections.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Election], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"student_id::text", f.StudentID}, {"fee_type_id::text", f.FeeTypeID}, {"year_id::text", f.YearID}, {"schedule_id::text", f.ScheduleID}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one election.
func (s Service) Get(ctx context.Context, id string) (Election, error) { return s.store().Get(ctx, id) }

// Create adds an election.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Election, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an election.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Election, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an election.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
