// Package lessonplans implements ACA-28 Lesson Plans: a teacher's plan for one subject of one class section. Rules (CTO
// defaults, listed in the PR as questions):
//   - a caller limited to class sections (a teacher) reads the published plans of those sections and every plan they
//     wrote themself, drafts included; any other plan answers as if it did not exist (404);
//   - only the author changes or deletes a plan (409 not_author); school-wide callers (Admin, Principal) may change any;
//   - a teacher plans only for their own class sections; the date, if given, lies inside the section's academic year.
package lessonplans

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

// ErrNotFound is returned when the plan does not exist in this institute or is hidden from the caller.
var ErrNotFound = resource.ErrNotFound

// ErrNotAuthor refuses a change by a class-section limited caller to a plan another teacher wrote.
var ErrNotAuthor = resource.ConflictError{Code: "not_author", Message: "Only the teacher who wrote a lesson plan can change or delete it."}

// Plan is a lesson plan as the API shows it.
type Plan struct {
	ID             string    `json:"id"`
	ClassSectionID string    `json:"classSectionId"`
	ClassName      string    `json:"className"`
	SubjectID      string    `json:"subjectId"`
	SubjectName    string    `json:"subjectName"`
	Title          string    `json:"title"`
	Objectives     *string   `json:"objectives"`
	Content        *string   `json:"content"`
	PlanDate       *string   `json:"planDate"`
	Period         *int      `json:"period"`
	Status         string    `json:"status"`
	TeacherName    *string   `json:"teacherName"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	ClassSectionID, SubjectID, Title string
	Objectives, Content, PlanDate    *string
	Period                           *int
	Status                           string
}

// Filter narrows a list. From and To bound the plan date (both inclusive).
type Filter struct{ ClassSectionID, SubjectID, Status, From, To string }

const t = "lesson_plans"

const (
	classNameExpr = `(SELECT c.name || ' ' || s.name FROM class_section_mappings m
		JOIN classes c ON c.tenant_id = m.tenant_id AND c.id = m.class_id
		JOIN sections s ON s.tenant_id = m.tenant_id AND s.id = m.section_id
		WHERE m.tenant_id = lesson_plans.tenant_id AND m.id = lesson_plans.class_section_id)`
	subjectNameExpr = `(SELECT x.name FROM subjects x WHERE x.tenant_id = lesson_plans.tenant_id AND x.id = lesson_plans.subject_id)`
	teacherNameExpr = `(SELECT u.display_name FROM users u WHERE u.tenant_id = lesson_plans.tenant_id AND u.id = lesson_plans.created_by)`
)

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"planDate": "plan_date", "title": "title", "className": classNameExpr, "subjectName": subjectNameExpr, "createdAt": "created_at"}

// DefaultSort shows the latest planned day first.
const DefaultSort = "-planDate"

const columns = `id::text, class_section_id::text, ` + classNameExpr + `, subject_id::text, ` + subjectNameExpr + `, title, objectives, content,
	plan_date::text, period, status, ` + teacherNameExpr + `, created_at, updated_at`

func scan(r resource.Scanner) (Plan, error) {
	var p Plan
	var period *int16
	err := r.Scan(&p.ID, &p.ClassSectionID, &p.ClassName, &p.SubjectID, &p.SubjectName, &p.Title, &p.Objectives, &p.Content,
		&p.PlanDate, &period, &p.Status, &p.TeacherName, &p.CreatedAt, &p.UpdatedAt)
	if period != nil {
		n := int(*period)
		p.Period = &n
	}
	return p, err
}

// Normalise trims and validates one plan on its own; rules that need other records are in check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.ClassSectionID, in.SubjectID, in.Title = strings.TrimSpace(in.ClassSectionID), strings.TrimSpace(in.SubjectID), strings.TrimSpace(in.Title)
	in.Objectives, in.Content, in.PlanDate = crud.TrimPtr(in.Objectives), crud.TrimPtr(in.Content), crud.TrimPtr(in.PlanDate)
	in.Status = strings.TrimSpace(in.Status)
	if in.Status == "" {
		in.Status = "draft"
	}
	refs.Require(&errs, "classSectionId", "a class section", in.ClassSectionID)
	refs.Require(&errs, "subjectId", "a subject", in.SubjectID)
	errs.Required("title", "title", in.Title, 200)
	errs.Optional("objectives", "objectives", in.Objectives, 2000)
	errs.Optional("content", "content", in.Content, 10000)
	if in.Period != nil {
		errs.Range("period", "period", *in.Period, 1, 12)
	}
	if in.Status != "draft" && in.Status != "published" {
		errs.Add("status", "invalid", "Status is draft or published.")
	}
	if in.PlanDate != nil {
		if _, err := time.Parse(crud.DateLayout, *in.PlanDate); err != nil {
			errs.Add("planDate", "invalid_date", "Enter the date as YYYY-MM-DD.")
		}
	}
	return in, errs.OrNil()
}

// inScope reports whether the caller may use class section mappingID: no class-section limit, or one of the caller's.
func inScope(ctx context.Context, mappingID string) bool {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return true
	}
	for _, id := range ids {
		if id == mappingID {
			return true
		}
	}
	return false
}

// author is the user a class-section limited caller is; "" when the caller is not limited.
func author(ctx context.Context) (string, bool) {
	if _, limited := scope.ClassSections(ctx); !limited {
		return "", false
	}
	who, _ := scope.OwnRecords(ctx)
	return who, true
}

// existing checks that the caller may see plan id (else not found) and, if limited, wrote it (else not author). It must
// run inside the write transaction.
func existing(ctx context.Context, tx pgx.Tx, id string) error {
	var mapping, status string
	var by *string
	err := tx.QueryRow(ctx, `SELECT class_section_id::text, status, created_by::text FROM lesson_plans WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&mapping, &status, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	who, limited := author(ctx)
	if !limited {
		return nil
	}
	mine := by != nil && who != "" && *by == who
	if !mine && !(status == "published" && inScope(ctx, mapping)) {
		return ErrNotFound
	}
	if !mine {
		return ErrNotAuthor
	}
	return nil
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	if id != "" {
		if err := existing(ctx, tx, id); err != nil {
			return err
		}
	}
	var fe crud.FieldErrors
	var start, end string
	err := tx.QueryRow(ctx, `SELECT y.start_date::text, y.end_date::text FROM class_section_mappings m
		JOIN academic_years y ON y.tenant_id = m.tenant_id AND y.id = m.year_id AND y.deleted_at IS NULL
		WHERE m.id::text = $1 AND m.deleted_at IS NULL`, in.ClassSectionID).Scan(&start, &end)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && !inScope(ctx, in.ClassSectionID)):
		// another teacher's section is reported exactly like a missing one
		fe.Add("classSectionId", "not_found", "This class section does not exist.")
	case err != nil:
		return err
	case in.PlanDate != nil && (*in.PlanDate < start || *in.PlanDate > end):
		fe.Add("planDate", "outside_year", "The date must be inside the academic year ("+start+" to "+end+").")
	}
	if err := refs.Live(ctx, tx, &fe, "subjectId", "subjects", in.SubjectID); err != nil {
		return err
	}
	return fe.OrNil()
}

var spec = resource.Spec[Plan, Input]{
	Table: t, Action: "lesson_plan", ResourceType: "lesson_plan",
	Columns: columns, Scan: scan, ID: func(p Plan) string { return p.ID },
	WriteColumns: []string{"class_section_id", "subject_id", "title", "objectives", "content", "plan_date", "period", "status"},
	Args: func(in Input) []any {
		return []any{in.ClassSectionID, in.SubjectID, in.Title, in.Objectives, in.Content, in.PlanDate, in.Period, in.Status}
	},
	SearchColumns: []string{"title", "objectives", subjectNameExpr},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise:    Normalise,
	Check:        check,
	BeforeDelete: existing,
	Constraints: map[string]crud.FieldError{
		"lesson_plans_tenant_id_class_section_id_fkey": {Field: "classSectionId", Code: "not_found", Message: "This class section does not exist."},
		"lesson_plans_tenant_id_subject_id_fkey":       {Field: "subjectId", Code: "not_found", Message: "This subject does not exist."},
	},
}

// Service reads and writes lesson plans.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Plan, Input] {
	return resource.Store[Plan, Input]{DB: s.DB, Spec: spec}
}

// visible is what a class-section limited caller may read: published plans of their sections, and their own plans.
func visible(ctx context.Context) (string, []any, bool) {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return "", nil, false
	}
	who, _ := scope.OwnRecords(ctx)
	return "((status = 'published' AND class_section_id::text = ANY(?)) OR created_by::text = ?)", []any{ids, who}, true
}

// List returns one page, narrowed to what the caller may read.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Plan], error) {
	var conds []resource.Cond
	for _, c := range []struct{ sql, v string }{
		{"class_section_id::text = ?", f.ClassSectionID}, {"subject_id::text = ?", f.SubjectID}, {"status = ?", f.Status},
		{"plan_date >= ?::date", f.From}, {"plan_date <= ?::date", f.To},
	} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.sql, Args: []any{c.v}})
		}
	}
	if sql, args, ok := visible(ctx); ok {
		conds = append(conds, resource.Cond{SQL: sql, Args: args})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one plan; one hidden from the caller is not found.
func (s Service) Get(ctx context.Context, id string) (Plan, error) {
	var out Plan
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		where, args := "id::text = $1", []any{id}
		if ids, limited := scope.ClassSections(ctx); limited {
			who, _ := scope.OwnRecords(ctx)
			where += " AND ((status = 'published' AND class_section_id::text = ANY($2)) OR created_by::text = $3)"
			args = append(args, ids, who)
		}
		p, found, err := s.store().FindIn(ctx, tx, where, args...)
		if err == nil && !found {
			err = ErrNotFound
		}
		out = p
		return err
	})
	return out, err
}

// Create adds a plan.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Plan, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a plan's fields; a teacher may change only their own.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Plan, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a plan; a teacher may delete only their own.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
