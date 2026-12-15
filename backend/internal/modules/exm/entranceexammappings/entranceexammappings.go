// Package entranceexammappings implements EXM-08 Entrance Exam Mapping: the classes an entrance exam is for. The
// academic year is the exam's, so an applicant registered for a mapped class in that year is a candidate for the exam
// (EXM-09 records candidates). A class appears at most once per exam. No personal data is stored here.
//
// Founder answers (A-34): a class may have more than one entrance exam in a year, and an applicant must pass every
// exam mapped to their class in that year to be eligible. The mapping allows it already; the pass-all rule is applied
// where results are known (EXM-04 results, ADM-05 admission), not here. The only registration criterion beyond the
// class is the applicant's age on a date (MinAgeMonths, MaxAgeMonths, AgeOnDate; see MeetsAgeCriteria).
package entranceexammappings

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the mapping does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Mapping is an entrance exam mapping as the API shows it.
type Mapping struct {
	ID                string    `json:"id"`
	EntranceExamID    string    `json:"entranceExamId"`
	EntranceExamCode  string    `json:"entranceExamCode"`
	EntranceExamTitle string    `json:"entranceExamTitle"`
	YearID            string    `json:"yearId"`
	YearName          string    `json:"yearName"`
	ClassID           string    `json:"classId"`
	ClassCode         string    `json:"classCode"`
	ClassName         string    `json:"className"`
	MinAgeMonths      *int      `json:"minAgeMonths"`
	MaxAgeMonths      *int      `json:"maxAgeMonths"`
	AgeOnDate         *string   `json:"ageOnDate"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. There is no year: it is the exam's.
type Input struct {
	EntranceExamID, ClassID    string
	MinAgeMonths, MaxAgeMonths *int
	AgeOnDate                  *string // YYYY-MM-DD
}

// Filter narrows a list.
type Filter struct{ EntranceExamID, YearID, ClassID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"className": "class_name", "entranceExamCode": "entrance_exam_code", "createdAt": "created_at"}

// DefaultSort lists by exam, then class.
const DefaultSort = "entranceExamCode"

func exam(col string) string {
	return `(SELECT e.` + col + ` FROM entrance_exams e WHERE e.tenant_id = entrance_exam_classes.tenant_id AND e.id = entrance_exam_classes.entrance_exam_id)`
}

func class(col string) string {
	return `(SELECT c.` + col + ` FROM classes c WHERE c.tenant_id = entrance_exam_classes.tenant_id AND c.id = entrance_exam_classes.class_id)`
}

var columns = `id::text, entrance_exam_id::text, ` + exam("code") + ` AS entrance_exam_code, ` + exam("title") + ` AS entrance_exam_title, ` +
	exam("year_id::text") + ` AS year_id,
	(SELECT y.name FROM academic_years y JOIN entrance_exams e ON e.tenant_id = y.tenant_id AND e.year_id = y.id
	  WHERE e.tenant_id = entrance_exam_classes.tenant_id AND e.id = entrance_exam_classes.entrance_exam_id) AS year_name,
	class_id::text, ` + class("code") + ` AS class_code, ` + class("name") + ` AS class_name,
	min_age_months, max_age_months, age_on_date::text, created_at, updated_at`

func scan(r resource.Scanner) (Mapping, error) {
	var m Mapping
	err := r.Scan(&m.ID, &m.EntranceExamID, &m.EntranceExamCode, &m.EntranceExamTitle, &m.YearID, &m.YearName, &m.ClassID, &m.ClassCode, &m.ClassName, &m.MinAgeMonths, &m.MaxAgeMonths, &m.AgeOnDate, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

// Normalise trims and validates one mapping on its own; rules that need other records are in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.EntranceExamID, in.ClassID = strings.TrimSpace(in.EntranceExamID), strings.TrimSpace(in.ClassID)
	refs.Require(&errs, "entranceExamId", "an entrance exam", in.EntranceExamID)
	refs.Require(&errs, "classId", "a class", in.ClassID)
	in.AgeOnDate = crud.TrimPtr(in.AgeOnDate)
	checkAge(&errs, in)
	return in, errs.OrNil()
}

// keepsClass is true when the mapping being edited already points at this class, so it can be saved again after the
// class became inactive; only a newly chosen class must be active.
func keepsClass(ctx context.Context, tx pgx.Tx, id, classID string) bool {
	if id == "" {
		return false
	}
	var current string
	if err := tx.QueryRow(ctx, `SELECT class_id::text FROM entrance_exam_classes WHERE id = $1::uuid`, id).Scan(&current); err != nil {
		return false
	}
	return strings.EqualFold(current, classID)
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var fe crud.FieldErrors
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM entrance_exams WHERE id::text = $1 AND deleted_at IS NULL`, in.EntranceExamID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		fe.Add("entranceExamId", "not_found", "This entrance exam does not exist.")
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM classes WHERE id::text = $1 AND deleted_at IS NULL`, in.ClassID).Scan(&status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fe.Add("classId", "not_found", "This class does not exist.")
	case err != nil:
		return err
	case status != "active" && !keepsClass(ctx, tx, id, in.ClassID):
		fe.Add("classId", "inactive", "This class is inactive. Choose an active one.")
	}
	return fe.OrNil()
}

var spec = resource.Spec[Mapping, Input]{
	Table: "entrance_exam_classes", Action: "entrance_exam_mappings", ResourceType: "entrance_exam_mapping",
	Columns: columns, Scan: scan, ID: func(m Mapping) string { return m.ID },
	WriteColumns: []string{"entrance_exam_id", "class_id", "min_age_months", "max_age_months", "age_on_date"},
	Args: func(in Input) []any {
		return []any{in.EntranceExamID, in.ClassID, in.MinAgeMonths, in.MaxAgeMonths, in.AgeOnDate}
	},
	SearchColumns: []string{exam("code"), exam("title"), class("code"), class("name")},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"entrance_exam_classes_uq":                              {Field: "classId", Code: "duplicate", Message: "This class is already mapped to this entrance exam."},
		"entrance_exam_classes_tenant_id_entrance_exam_id_fkey": {Field: "entranceExamId", Code: "not_found", Message: "This entrance exam does not exist."},
		"entrance_exam_classes_tenant_id_class_id_fkey":         {Field: "classId", Code: "not_found", Message: "This class does not exist."},
		"entrance_exam_classes_age_order_ck":                    {Field: "maxAgeMonths", Code: "below_min", Message: ageOrderMessage},
		"entrance_exam_classes_age_date_ck":                     {Field: "ageOnDate", Code: "required", Message: ageDateMessage},
	},
}

// Service reads and writes entrance exam mappings.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Mapping, Input] {
	return resource.Store[Mapping, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of mappings.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Mapping], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"entrance_exam_id::text", f.EntranceExamID}, {exam("year_id::text"), f.YearID}, {"class_id::text", f.ClassID}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one mapping.
func (s Service) Get(ctx context.Context, id string) (Mapping, error) {
	return s.store().Get(ctx, id)
}

// Create maps a class to an entrance exam.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Mapping, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a mapping's exam or class.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Mapping, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete removes a class from an entrance exam.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
