// Package entranceexams implements EXM-03 Entrance Exams: an admission test for applicants to an academic year, on
// one day, between a start and an end time, with maximum and passing marks. The database numbers each exam
// (EEX-000123). The classes an exam is for are EXM-08 (package entranceexammappings). No personal data is stored here.
package entranceexams

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/marks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the entrance exam does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxMarks is the highest maximum an entrance exam may have.
const MaxMarks = marks.MaxMarks

// EntranceExam is an entrance exam as the API shows it. Times are "HH:MM", India time.
type EntranceExam struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	YearID       string    `json:"yearId"`
	YearName     string    `json:"yearName"`
	Title        string    `json:"title"`
	ExamDate     string    `json:"examDate"`
	ExamCentre   *string   `json:"examCentre"`
	StartTime    string    `json:"startTime"`
	EndTime      string    `json:"endTime"`
	MaxMarks     int       `json:"maxMarks"`
	PassingMarks float64   `json:"passingMarks"`
	Instructions *string   `json:"instructions"`
	ClassCount   int       `json:"classCount"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. There is no code: the database numbers each exam.
type Input struct {
	YearID, Title, ExamDate string
	ExamCentre              *string
	StartTime, EndTime      string
	MaxMarks                int
	PassingMarks            float64 // up to two decimals (founder answer A-30 d)
	Instructions            *string
}

// Filter narrows a list.
type Filter struct{ YearID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "title": "lower(title)", "examDate": "exam_date", "createdAt": "created_at"}

// DefaultSort shows the latest exam first.
const DefaultSort = "-examDate"

const columns = `id::text, code, year_id::text,
	(SELECT y.name FROM academic_years y WHERE y.tenant_id = entrance_exams.tenant_id AND y.id = entrance_exams.year_id) AS year_name,
	title, exam_date::text, exam_centre, to_char(start_time, 'HH24:MI'), to_char(end_time, 'HH24:MI'), max_marks, passing_marks::float8, instructions,
	(SELECT count(*)::int FROM entrance_exam_classes m WHERE m.tenant_id = entrance_exams.tenant_id AND m.entrance_exam_id = entrance_exams.id AND m.deleted_at IS NULL) AS class_count,
	created_at, updated_at`

func scan(r resource.Scanner) (EntranceExam, error) {
	var e EntranceExam
	err := r.Scan(&e.ID, &e.Code, &e.YearID, &e.YearName, &e.Title, &e.ExamDate, &e.ExamCentre, &e.StartTime, &e.EndTime, &e.MaxMarks, &e.PassingMarks,
		&e.Instructions, &e.ClassCount, &e.CreatedAt, &e.UpdatedAt)
	return e, err
}

var timeRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Normalise trims and validates one entrance exam on its own; rules that need other records are in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.YearID, in.Title, in.ExamDate = strings.TrimSpace(in.YearID), strings.TrimSpace(in.Title), strings.TrimSpace(in.ExamDate)
	in.StartTime, in.EndTime = strings.TrimSpace(in.StartTime), strings.TrimSpace(in.EndTime)
	in.ExamCentre, in.Instructions = crud.TrimPtr(in.ExamCentre), crud.TrimPtr(in.Instructions)
	refs.Require(&errs, "yearId", "an academic year", in.YearID)
	errs.Required("title", "a title", in.Title, 150)
	if _, err := time.Parse(crud.DateLayout, in.ExamDate); err != nil {
		errs.Add("examDate", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	errs.Optional("examCentre", "the exam centre", in.ExamCentre, 200)
	errs.Optional("instructions", "the instructions", in.Instructions, 2000)
	timesOK := true
	for _, t := range []struct{ field, v string }{{"startTime", in.StartTime}, {"endTime", in.EndTime}} {
		if !timeRE.MatchString(t.v) {
			errs.Add(t.field, "invalid_time", "Enter the time as HH:MM, for example 09:30.")
			timesOK = false
		}
	}
	if timesOK && in.EndTime <= in.StartTime { // HH:MM compares correctly as text
		errs.Add("endTime", "before_start", "The end time must be after the start time.")
	}
	errs.Range("maxMarks", "maximum marks", in.MaxMarks, 1, MaxMarks)
	in.PassingMarks = marks.Passing(&errs, "passingMarks", in.PassingMarks, in.MaxMarks)
	return in, errs.OrNil()
}

var spec = resource.Spec[EntranceExam, Input]{
	Table: "entrance_exams", Action: "entrance_exams", ResourceType: "entrance_exam",
	Columns: columns, Scan: scan, ID: func(e EntranceExam) string { return e.ID },
	WriteColumns: []string{"year_id", "title", "exam_date", "exam_centre", "start_time", "end_time", "max_marks", "passing_marks", "instructions"},
	Args: func(in Input) []any {
		return []any{in.YearID, in.Title, in.ExamDate, in.ExamCentre, in.StartTime, in.EndTime, in.MaxMarks, in.PassingMarks, in.Instructions}
	},
	SearchColumns: []string{"code", "title", "exam_centre"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check: func(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
		var fe crud.FieldErrors
		if err := refs.Live(ctx, tx, &fe, "yearId", "academic_years", in.YearID); err != nil {
			return err
		}
		return fe.OrNil()
	},
	// an exam still mapped to classes cannot be deleted: applicants of those classes would lose their exam
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		if err := refs.Used(ctx, tx, id, `SELECT count(*) FROM entrance_exam_classes WHERE entrance_exam_id::text = $1 AND deleted_at IS NULL`,
			"This entrance exam is still mapped to classes. Remove the mappings first."); err != nil {
			return err
		}
		// candidates still registered (EXM-09) would lose their exam; withdrawn ones are history and do not block
		return refs.Used(ctx, tx, id, `SELECT count(*) FROM entrance_exam_registrations WHERE entrance_exam_id::text = $1 AND status = 'registered' AND deleted_at IS NULL`,
			"Applicants are still registered for this entrance exam. Withdraw them first.")
	},
	Constraints: map[string]crud.FieldError{
		"entrance_exams_tenant_id_year_id_fkey": {Field: "yearId", Code: "not_found", Message: "This academic year does not exist."},
	},
}

// Service reads and writes entrance exams.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[EntranceExam, Input] {
	return resource.Store[EntranceExam, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of entrance exams.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[EntranceExam], error) {
	var conds []resource.Cond
	if f.YearID != "" {
		conds = append(conds, resource.Cond{SQL: "year_id::text = ?", Args: []any{f.YearID}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one entrance exam.
func (s Service) Get(ctx context.Context, id string) (EntranceExam, error) {
	return s.store().Get(ctx, id)
}

// Create adds an entrance exam.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (EntranceExam, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an entrance exam's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (EntranceExam, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an entrance exam that is mapped to no class.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
