// Package attendanceregisters implements ATT-09 Attendance Registers: the attendance sheet of one class section on
// one day. The database numbers each register (ATR-000123).
package attendanceregisters

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the register does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Register is an attendance register as the API shows it.
type Register struct {
	ID             string    `json:"id"`
	Code           string    `json:"code"`
	YearID         string    `json:"yearId"`
	YearName       string    `json:"yearName"`
	ClassID        string    `json:"classId"`
	ClassCode      string    `json:"classCode"`
	ClassName      string    `json:"className"`
	SectionID      string    `json:"sectionId"`
	SectionCode    string    `json:"sectionCode"`
	SectionName    string    `json:"sectionName"`
	AttendanceDate string    `json:"attendanceDate"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. There is no code: the database numbers each register.
type Input struct {
	YearID         string
	ClassID        string
	SectionID      string
	AttendanceDate string
}

// Filter narrows a list.
type Filter struct{ YearID, ClassID, SectionID, AttendanceDate string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "attendanceDate": "attendance_date", "className": "class_name", "sectionName": "section_name", "createdAt": "created_at"}

// DefaultSort shows the newest day first.
const DefaultSort = "-attendanceDate"

const columns = `id::text, code, year_id::text,
	(SELECT y.name FROM academic_years y WHERE y.tenant_id = attendance_registers.tenant_id AND y.id = attendance_registers.year_id) AS year_name,
	class_id::text,
	(SELECT c.code FROM classes c WHERE c.tenant_id = attendance_registers.tenant_id AND c.id = attendance_registers.class_id) AS class_code,
	(SELECT c.name FROM classes c WHERE c.tenant_id = attendance_registers.tenant_id AND c.id = attendance_registers.class_id) AS class_name,
	section_id::text,
	(SELECT s.code FROM sections s WHERE s.tenant_id = attendance_registers.tenant_id AND s.id = attendance_registers.section_id) AS section_code,
	(SELECT s.name FROM sections s WHERE s.tenant_id = attendance_registers.tenant_id AND s.id = attendance_registers.section_id) AS section_name,
	attendance_date::text, created_at, updated_at`

func scan(r resource.Scanner) (Register, error) {
	var g Register
	err := r.Scan(&g.ID, &g.Code, &g.YearID, &g.YearName, &g.ClassID, &g.ClassCode, &g.ClassName, &g.SectionID, &g.SectionCode, &g.SectionName, &g.AttendanceDate, &g.CreatedAt, &g.UpdatedAt)
	return g, err
}

// Normalise trims and validates one register on its own; rules that need other records are in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.YearID, in.ClassID, in.SectionID = strings.TrimSpace(in.YearID), strings.TrimSpace(in.ClassID), strings.TrimSpace(in.SectionID)
	in.AttendanceDate = strings.TrimSpace(in.AttendanceDate)
	refs.Require(&errs, "yearId", "an academic year", in.YearID)
	refs.Require(&errs, "classId", "a class", in.ClassID)
	refs.Require(&errs, "sectionId", "a section", in.SectionID)
	if _, err := time.Parse("2006-01-02", in.AttendanceDate); err != nil {
		errs.Add("attendanceDate", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	return in, errs.OrNil()
}

var spec = resource.Spec[Register, Input]{
	Table: "attendance_registers", Action: "attendance_registers", ResourceType: "attendance_register",
	Columns: columns, Scan: scan, ID: func(g Register) string { return g.ID },
	WriteColumns: []string{"year_id", "class_id", "section_id", "attendance_date"},
	Args: func(in Input) []any {
		return []any{in.YearID, in.ClassID, in.SectionID, in.AttendanceDate}
	},
	SearchColumns: []string{
		"code",
		"(SELECT c.name FROM classes c WHERE c.tenant_id = attendance_registers.tenant_id AND c.id = attendance_registers.class_id)",
		"(SELECT s.name FROM sections s WHERE s.tenant_id = attendance_registers.tenant_id AND s.id = attendance_registers.section_id)",
	},
	Sorts: SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check: func(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
		start, end, err := yearcheck.Dates(ctx, tx, in.YearID)
		if err != nil {
			return err
		}
		var fe crud.FieldErrors
		for _, r := range []struct{ field, table, id string }{{"classId", "classes", in.ClassID}, {"sectionId", "sections", in.SectionID}} {
			if err := refs.Live(ctx, tx, &fe, r.field, r.table, r.id); err != nil {
				return err
			}
		}
		if len(fe) > 0 {
			return fe
		}
		if in.AttendanceDate < start || in.AttendanceDate > end {
			fe.Add("attendanceDate", "outside_year", "The date must be inside the academic year ("+start+" to "+end+").")
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM class_section_mappings WHERE year_id::text = $1 AND class_id::text = $2 AND section_id::text = $3 AND deleted_at IS NULL`,
			in.YearID, in.ClassID, in.SectionID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			fe.Add("sectionId", "not_mapped", "This section is not mapped to this class in this academic year.")
		}
		return fe.OrNil()
	},
	Constraints: map[string]crud.FieldError{
		"attendance_registers_day_uq":                    {Field: "attendanceDate", Code: "duplicate", Message: "This class section already has a register for this day."},
		"attendance_registers_tenant_id_year_id_fkey":    {Field: "yearId", Code: "not_found", Message: "This academic year does not exist."},
		"attendance_registers_tenant_id_class_id_fkey":   {Field: "classId", Code: "not_found", Message: "This class does not exist."},
		"attendance_registers_tenant_id_section_id_fkey": {Field: "sectionId", Code: "not_found", Message: "This section does not exist."},
	},
}

// Service reads and writes attendance registers.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Register, Input] {
	return resource.Store[Register, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of registers.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Register], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"year_id::text", f.YearID}, {"class_id::text", f.ClassID}, {"section_id::text", f.SectionID}, {"attendance_date::text", f.AttendanceDate}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one register.
func (s Service) Get(ctx context.Context, id string) (Register, error) { return s.store().Get(ctx, id) }

// Create adds a register.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Register, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a register's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Register, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a register.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
