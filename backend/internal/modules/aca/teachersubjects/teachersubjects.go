// Package teachersubjects implements ACA-32 Teacher Subject Mappings: which teacher takes which subject in which class
// section of an academic year, and the weekly load. A teacher whose grant is limited to class sections sees only the
// rows of those sections (read only; writes need a tenant-wide grant, see scopedResources).
package teachersubjects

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
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the mapping does not exist, or is outside the caller's class sections.
var ErrNotFound = resource.ErrNotFound

// TeacherSubject is a mapping as the API shows it.
type TeacherSubject struct {
	ID             string    `json:"id"`
	ClassSectionID string    `json:"classSectionId"`
	YearID         string    `json:"yearId"`
	ClassName      string    `json:"className"`
	SubjectID      string    `json:"subjectId"`
	SubjectCode    string    `json:"subjectCode"`
	SubjectName    string    `json:"subjectName"`
	TeacherID      string    `json:"teacherId"`
	TeacherName    string    `json:"teacherName"`
	PeriodsPerWeek *int      `json:"periodsPerWeek"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	ClassSectionID, SubjectID, TeacherID string
	PeriodsPerWeek                       *int
}

// Filter narrows a list.
type Filter struct{ ClassSectionID, SubjectID, TeacherID, YearID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"className": "class_name", "subjectName": "subject_name", "teacherName": "teacher_name", "periodsPerWeek": "periods_per_week", "createdAt": "created_at"}

// DefaultSort lists classes in name order, then subjects.
const DefaultSort = "className,subjectName,teacherName"

const (
	sectionOf = `(SELECT m.%s FROM class_section_mappings m WHERE m.tenant_id = teacher_subject_mappings.tenant_id AND m.id = teacher_subject_mappings.class_section_id)`
	classExpr = `(SELECT c.name || ' ' || s.name FROM class_section_mappings m
		JOIN classes c ON c.tenant_id = m.tenant_id AND c.id = m.class_id
		JOIN sections s ON s.tenant_id = m.tenant_id AND s.id = m.section_id
		WHERE m.tenant_id = teacher_subject_mappings.tenant_id AND m.id = teacher_subject_mappings.class_section_id)`
	subjectExpr = `(SELECT s.%s FROM subjects s WHERE s.tenant_id = teacher_subject_mappings.tenant_id AND s.id = teacher_subject_mappings.subject_id)`
	teacherExpr = `(SELECT u.display_name FROM users u WHERE u.tenant_id = teacher_subject_mappings.tenant_id AND u.id = teacher_subject_mappings.teacher_id)`
)

var columns = `id::text, class_section_id::text, ` + strings.Replace(sectionOf, "%s", "year_id::text", 1) + ` AS year_id, ` + classExpr + ` AS class_name,
	subject_id::text, ` + strings.Replace(subjectExpr, "%s", "code", 1) + ` AS subject_code, ` + strings.Replace(subjectExpr, "%s", "name", 1) + ` AS subject_name,
	teacher_id::text, ` + teacherExpr + ` AS teacher_name, periods_per_week, created_at, updated_at`

func scan(r resource.Scanner) (TeacherSubject, error) {
	var m TeacherSubject
	err := r.Scan(&m.ID, &m.ClassSectionID, &m.YearID, &m.ClassName, &m.SubjectID, &m.SubjectCode, &m.SubjectName, &m.TeacherID, &m.TeacherName, &m.PeriodsPerWeek, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

// Normalise trims and validates one mapping on its own; rules that need other records are in check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.ClassSectionID, in.SubjectID, in.TeacherID = strings.TrimSpace(in.ClassSectionID), strings.TrimSpace(in.SubjectID), strings.TrimSpace(in.TeacherID)
	refs.Require(&errs, "classSectionId", "a class section", in.ClassSectionID)
	refs.Require(&errs, "subjectId", "a subject", in.SubjectID)
	refs.Require(&errs, "teacherId", "a teacher", in.TeacherID)
	if in.PeriodsPerWeek != nil && (*in.PeriodsPerWeek < 0 || *in.PeriodsPerWeek > 60) {
		errs.Add("periodsPerWeek", "out_of_range", "Periods a week must be between 0 and 60.")
	}
	return in, errs.OrNil()
}

func check(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
	var fe crud.FieldErrors
	var yearID, classID, sectionID string
	err := tx.QueryRow(ctx, `SELECT year_id::text, class_id::text, section_id::text FROM class_section_mappings WHERE id::text = $1 AND deleted_at IS NULL`, in.ClassSectionID).Scan(&yearID, &classID, &sectionID)
	if errors.Is(err, pgx.ErrNoRows) {
		fe.Add("classSectionId", "not_found", "This class section does not exist.")
	} else if err != nil {
		return err
	}
	if err := refs.Live(ctx, tx, &fe, "subjectId", "subjects", in.SubjectID); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE id::text = $1 AND deleted_at IS NULL AND status <> 'disabled'`, in.TeacherID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		fe.Add("teacherId", "not_found", "This teacher does not exist, or the account is disabled.")
	}
	if len(fe) == 0 {
		// the subject must be taught to the class that year: mapped to the whole class, or to this section
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM subject_class_mappings WHERE year_id::text = $1 AND class_id::text = $2 AND subject_id::text = $3
			AND (section_id IS NULL OR section_id::text = $4) AND deleted_at IS NULL`, yearID, classID, in.SubjectID, sectionID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			fe.Add("subjectId", "not_in_class", "This subject is not mapped to this class for this year. Map it first.")
		}
	}
	return fe.OrNil()
}

var spec = resource.Spec[TeacherSubject, Input]{
	Table: "teacher_subject_mappings", Action: "teacher_subject_mappings", ResourceType: "teacher_subject_mapping",
	Columns: columns, Scan: scan, ID: func(m TeacherSubject) string { return m.ID },
	WriteColumns:  []string{"class_section_id", "subject_id", "teacher_id", "periods_per_week"},
	Args:          func(in Input) []any { return []any{in.ClassSectionID, in.SubjectID, in.TeacherID, in.PeriodsPerWeek} },
	SearchColumns: []string{classExpr, strings.Replace(subjectExpr, "%s", "name", 1), teacherExpr},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"teacher_subject_mappings_uq":                              {Field: "teacherId", Code: "duplicate", Message: "This teacher already takes this subject in this class section."},
		"teacher_subject_mappings_tenant_id_class_section_id_fkey": {Field: "classSectionId", Code: "not_found", Message: "This class section does not exist."},
		"teacher_subject_mappings_tenant_id_subject_id_fkey":       {Field: "subjectId", Code: "not_found", Message: "This subject does not exist."},
		"teacher_subject_mappings_tenant_id_teacher_id_fkey":       {Field: "teacherId", Code: "not_found", Message: "This teacher does not exist."},
	},
}

// Service reads and writes teacher-subject mappings.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[TeacherSubject, Input] {
	return resource.Store[TeacherSubject, Input]{DB: s.DB, Spec: spec}
}

// List returns one page, narrowed to the caller's class sections.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[TeacherSubject], error) {
	var conds []resource.Cond
	for _, c := range []struct{ sql, v string }{
		{"class_section_id::text = ?", f.ClassSectionID}, {"subject_id::text = ?", f.SubjectID}, {"teacher_id::text = ?", f.TeacherID},
		{"EXISTS (SELECT 1 FROM class_section_mappings m WHERE m.tenant_id = teacher_subject_mappings.tenant_id AND m.id = teacher_subject_mappings.class_section_id AND m.year_id::text = ?)", f.YearID},
	} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.sql, Args: []any{c.v}})
		}
	}
	if ids, limited := scope.ClassSections(ctx); limited {
		conds = append(conds, resource.Cond{SQL: "class_section_id::text = ANY(?)", Args: []any{ids}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one mapping; one outside the caller's class sections is not found.
func (s Service) Get(ctx context.Context, id string) (TeacherSubject, error) {
	var out TeacherSubject
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		where, args := "id::text = $1", []any{id}
		if ids, limited := scope.ClassSections(ctx); limited {
			where, args = where+" AND class_section_id::text = ANY($2)", append(args, ids)
		}
		m, found, err := s.store().FindIn(ctx, tx, where, args...)
		if err == nil && !found {
			err = ErrNotFound
		}
		out = m
		return err
	})
	return out, err
}

// Create adds a mapping.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (TeacherSubject, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a mapping's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (TeacherSubject, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a mapping.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
