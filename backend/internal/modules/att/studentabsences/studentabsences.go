// Package studentabsences implements ATT-04 Student Absences: a report that a student is or was away for some days.
// The database numbers each report (ABS-000123). A report can describe an illness, so reads are audited and a
// class-section grant only reaches the students of its own sections, for reads and writes alike (A-33).
package studentabsences

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the report does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Stages are the allowed report stages.
var Stages = []string{"reported", "excused", "not_excused"}

// Absence is an absence report as the API shows it.
type Absence struct {
	ID               string    `json:"id"`
	Code             string    `json:"code"`
	StudentID        string    `json:"studentId"`
	RegistrationCode string    `json:"registrationCode"`
	StudentName      string    `json:"studentName"`
	ClassName        *string   `json:"className"`
	Reason           string    `json:"reason"`
	FirstDayAway     string    `json:"firstDayAway"`
	LastDayAway      string    `json:"lastDayAway"`
	ExcuseRequested  bool      `json:"excuseRequested"`
	Stage            string    `json:"stage"`
	ReportedBy       *string   `json:"reportedBy"`
	Note             *string   `json:"note"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. There is no code: the database numbers each report.
type Input struct {
	StudentID       string
	Reason          string
	FirstDayAway    string
	LastDayAway     string
	ExcuseRequested bool
	Stage           string
	ReportedBy      *string
	Note            *string
}

// Filter narrows a list.
type Filter struct {
	StudentID, Stage string
	ExcuseRequested  *bool
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "studentName": "student_name", "firstDayAway": "first_day_away", "lastDayAway": "last_day_away", "stage": "stage", "createdAt": "created_at"}

// DefaultSort shows the latest absence first.
const DefaultSort = "-firstDayAway"

const t = "student_absence_reports"

const studentSub = "(SELECT %s FROM students x WHERE x.tenant_id = " + t + ".tenant_id AND x.id = " + t + ".student_id)"

func student(expr string) string { return strings.Replace(studentSub, "%s", expr, 1) }

var nameExpr = student("btrim(x.first_name || ' ' || COALESCE(x.last_name, ''))")

const columns = `id::text, code, student_id::text,
	(SELECT x.registration_code FROM students x WHERE x.tenant_id = student_absence_reports.tenant_id AND x.id = student_absence_reports.student_id) AS registration_code,
	(SELECT btrim(x.first_name || ' ' || COALESCE(x.last_name, '')) FROM students x WHERE x.tenant_id = student_absence_reports.tenant_id AND x.id = student_absence_reports.student_id) AS student_name,
	(SELECT c.name FROM student_enrollments e JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
		WHERE e.tenant_id = student_absence_reports.tenant_id AND e.student_id = student_absence_reports.student_id AND e.status = 'enrolled' AND e.deleted_at IS NULL
		ORDER BY e.created_at DESC LIMIT 1) AS class_name,
	reason, first_day_away::text, last_day_away::text, excuse_requested, stage, reported_by, note, created_at, updated_at`

func scan(r resource.Scanner) (Absence, error) {
	var a Absence
	err := r.Scan(&a.ID, &a.Code, &a.StudentID, &a.RegistrationCode, &a.StudentName, &a.ClassName, &a.Reason, &a.FirstDayAway, &a.LastDayAway,
		&a.ExcuseRequested, &a.Stage, &a.ReportedBy, &a.Note, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func date(errs *crud.FieldErrors, field, label, v string) bool {
	if _, err := time.Parse("2006-01-02", v); err != nil {
		errs.Add(field, "invalid_date", "Enter the "+label+" as YYYY-MM-DD.")
		return false
	}
	return true
}

// Normalise trims, defaults and validates one report on its own; the student is checked in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.StudentID, in.Reason = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.Reason)
	in.FirstDayAway, in.LastDayAway = strings.TrimSpace(in.FirstDayAway), strings.TrimSpace(in.LastDayAway)
	in.ReportedBy, in.Note = crud.TrimPtr(in.ReportedBy), crud.TrimPtr(in.Note)
	in.Stage = strings.ToLower(strings.TrimSpace(in.Stage))
	if in.Stage == "" {
		in.Stage = "reported"
	}
	refs.Require(&errs, "studentId", "a student", in.StudentID)
	errs.Required("reason", "reason", in.Reason, 500)
	errs.Optional("reportedBy", "reported by", in.ReportedBy, 100)
	errs.Optional("note", "note", in.Note, 1000)
	errs.Choice("stage", in.Stage, Stages...)
	first := date(&errs, "firstDayAway", "first day away", in.FirstDayAway)
	last := date(&errs, "lastDayAway", "last day away", in.LastDayAway)
	if first && last && in.LastDayAway < in.FirstDayAway {
		errs.Add("lastDayAway", "before_first_day", "The last day away cannot be before the first day.")
	}
	return in, errs.OrNil()
}

var spec = resource.Spec[Absence, Input]{
	Table: t, Action: "student_absences", ResourceType: "student_absence",
	Columns: columns, Scan: scan, ID: func(a Absence) string { return a.ID },
	WriteColumns: []string{"student_id", "reason", "first_day_away", "last_day_away", "excuse_requested", "stage", "reported_by", "note"},
	Args: func(in Input) []any {
		return []any{in.StudentID, in.Reason, in.FirstDayAway, in.LastDayAway, in.ExcuseRequested, in.Stage, in.ReportedBy, in.Note}
	},
	SearchColumns: []string{"code", "reason", student("x.registration_code"), nameExpr},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		if id != "" {
			if err := storedVisible(ctx, tx, id); err != nil {
				return err
			}
		}
		ok, err := within(ctx, tx, "students", "id", in.StudentID, studentInScope)
		if err != nil {
			return err
		}
		if !ok {
			return crud.FieldErrors{{Field: "studentId", Code: "not_found", Message: "This student does not exist."}}
		}
		return nil
	},
	BeforeDelete: storedVisible,
	Restrict:     reportInScope,
	Constraints: map[string]crud.FieldError{
		"student_absence_reports_tenant_id_student_id_fkey": {Field: "studentId", Code: "not_found", Message: "This student does not exist."},
		"student_absence_reports_days_ck":                   {Field: "lastDayAway", Code: "before_first_day", Message: "The last day away cannot be before the first day."},
	},
}

var (
	reportInScope  = stuscope.Student(t, "student_id")
	studentInScope = stuscope.Student("students", "id")
)

// within reports whether the live row id of table exists and, when the caller has a class-section limit, falls inside
// it (inScope is the table's stuscope condition).
func within(ctx context.Context, tx pgx.Tx, table, idCol, id string, inScope func(context.Context) (resource.Cond, bool)) (bool, error) {
	args := []any{id}
	where := idCol + "::text = $1 AND deleted_at IS NULL"
	if c, limited := inScope(ctx); limited {
		sql := c.SQL
		for _, a := range c.Args {
			args = append(args, a)
			sql = strings.Replace(sql, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		where += " AND " + sql
	}
	var ok bool
	// table and idCol are constants of this package, never request text
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE "+where+")", args...).Scan(&ok)
	return ok, err
}

// storedVisible refuses a change or delete of a report the caller may not see: a teacher limited to class sections
// writes only the reports of students enrolled in them, and any other report is not found (404), as on a read.
func storedVisible(ctx context.Context, tx pgx.Tx, id string) error {
	ok, err := within(ctx, tx, t, "id", id, reportInScope)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return err
}

// Service reads and writes absence reports.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Absence, Input] {
	return resource.Store[Absence, Input]{DB: s.DB, Spec: spec}
}

func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	if f.StudentID != "" {
		conds = append(conds, resource.Cond{SQL: "student_id::text = ?", Args: []any{f.StudentID}})
	}
	if f.Stage != "" {
		conds = append(conds, resource.Cond{SQL: "stage = ?", Args: []any{f.Stage}})
	}
	if f.ExcuseRequested != nil {
		conds = append(conds, resource.Cond{SQL: "excuse_requested = ?", Args: []any{*f.ExcuseRequested}})
	}
	return conds
}

// ListAudited returns one page. The read is audited with the paging and filters, never the search text (a child's name).
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Absence], error) {
	meta := map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "studentId": f.StudentID, "stage": f.Stage}
	return s.store().ListAudited(ctx, a, meta, q, filterConds(f)...)
}

// View returns one report; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Absence, error) {
	return s.store().View(ctx, a, id)
}

// Create adds a report.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Absence, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a report's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Absence, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a report.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
