// Package assignments implements ASG-02 Assignments: homework, classwork or a project set for one class section in one
// subject. The database numbers each assignment (ASG-000123). A teacher's class-section grant reaches only the
// assignments of its own class sections: reads are narrowed, and every write checks the class section, so a teacher can
// neither see nor change, nor create for, another section. Assignments describe work, not a child, so reads are not
// audited; writes are, like every resource.
package assignments

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/colleagues"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the assignment does not exist in this institute or is outside the caller's sections.
var ErrNotFound = resource.ErrNotFound

// Allowed values.
var (
	Types      = []string{"homework", "classwork", "project", "other"}
	Lifecycles = []string{"draft", "published", "closed"}
)

// MaxScore is the highest maximum score (numeric(7,2)).
const MaxScore = 99999.99

// Assignment is an assignment as the API shows it.
type Assignment struct {
	ID              string    `json:"id"`
	Code            string    `json:"code"`
	ClassSectionID  string    `json:"classSectionId"`
	YearID          string    `json:"yearId"`
	YearName        string    `json:"yearName"`
	ClassName       string    `json:"className"`
	SectionName     string    `json:"sectionName"`
	SubjectID       string    `json:"subjectId"`
	SubjectName     string    `json:"subjectName"`
	TeacherID       string    `json:"teacherId"`
	TeacherName     string    `json:"teacherName"`
	Title           string    `json:"title"`
	AssignmentType  string    `json:"assignmentType"`
	Instructions    *string   `json:"instructions"`
	AssignedOn      string    `json:"assignedOn"`
	DueOn           string    `json:"dueOn"`
	MaxScore        *float64  `json:"maxScore"`
	AllowLate       bool      `json:"allowLate"`
	AllowChanges    bool      `json:"allowChanges"`
	Lifecycle       string    `json:"lifecycle"`
	SubmissionCount int       `json:"submissionCount"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. There is no code: the database numbers each assignment.
type Input struct {
	ClassSectionID string
	SubjectID      string
	TeacherID      string
	Title          string
	AssignmentType string
	Instructions   *string
	AssignedOn     string
	DueOn          string
	MaxScore       *float64
	AllowLate      bool
	AllowChanges   bool
	Lifecycle      string
	Status         string
}

// Filter narrows a list. DueFrom and DueTo bound the due date; Counted keeps (true) or leaves out (false) the
// assignments that assignment insights count, so a drill-down from a figure lists exactly what it counts.
type Filter struct {
	YearID, ClassSectionID, SubjectID, TeacherID string
	AssignmentType, Lifecycle, Status            string
	DueFrom, DueTo                               string
	Counted                                      *bool
}

// CountedSQL is true for an assignment that assignment insights count: published or closed, and active. Drafts are
// still being written and an inactive assignment was withdrawn. It reads the columns of the alias given.
func CountedSQL(alias string) string {
	return "(" + alias + ".lifecycle IN ('published', 'closed') AND " + alias + ".status = 'active')"
}

const t = "assignments"

// mapping reads one value of the assignment's class section; join adds the tables expr needs.
func mapping(expr, join string) string {
	return `(SELECT ` + expr + ` FROM class_section_mappings m ` + join + ` WHERE m.tenant_id = assignments.tenant_id AND m.id = assignments.class_section_id)`
}

var (
	subjectName = `(SELECT s.name FROM subjects s WHERE s.tenant_id = assignments.tenant_id AND s.id = assignments.subject_id)`
	teacherName = `(SELECT u.display_name FROM users u WHERE u.tenant_id = assignments.tenant_id AND u.id = assignments.teacher_id)`
)

var columns = `id::text, code, class_section_id::text,
	` + mapping("m.year_id::text", "") + `,
	` + mapping("y.name", "JOIN academic_years y ON y.tenant_id = m.tenant_id AND y.id = m.year_id") + `,
	` + mapping("c.name", "JOIN classes c ON c.tenant_id = m.tenant_id AND c.id = m.class_id") + `,
	` + mapping("sc.name", "JOIN sections sc ON sc.tenant_id = m.tenant_id AND sc.id = m.section_id") + `,
	subject_id::text, ` + subjectName + `, teacher_id::text, ` + teacherName + `,
	title, assignment_type, instructions, assigned_on::text, due_on::text, max_score::float8, allow_late, allow_changes, lifecycle,
	(SELECT count(*)::int FROM assignment_submissions x WHERE x.tenant_id = assignments.tenant_id AND x.assignment_id = assignments.id AND x.deleted_at IS NULL),
	status, created_at, updated_at`

func scan(r resource.Scanner) (Assignment, error) {
	var a Assignment
	err := r.Scan(&a.ID, &a.Code, &a.ClassSectionID, &a.YearID, &a.YearName, &a.ClassName, &a.SectionName, &a.SubjectID, &a.SubjectName,
		&a.TeacherID, &a.TeacherName, &a.Title, &a.AssignmentType, &a.Instructions, &a.AssignedOn, &a.DueOn, &a.MaxScore, &a.AllowLate,
		&a.AllowChanges, &a.Lifecycle, &a.SubmissionCount, &a.Status, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "title": "lower(title)", "dueOn": "due_on", "assignedOn": "assigned_on",
	"subjectName": "lower(" + subjectName + ")", "lifecycle": "lifecycle", "createdAt": "created_at"}

// DefaultSort shows the latest due date first.
const DefaultSort = "-dueOn"

// TwoDecimals reports whether v has at most two decimals (a score such as 7.5 or 12.25).
func TwoDecimals(v float64) bool {
	c := v * 100
	return math.Abs(c-math.Round(c)) < 1e-6
}

// Normalise trims, defaults and validates one assignment on its own; references are checked in check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.ClassSectionID, in.SubjectID, in.TeacherID = strings.TrimSpace(in.ClassSectionID), strings.TrimSpace(in.SubjectID), strings.TrimSpace(in.TeacherID)
	in.Title = strings.TrimSpace(in.Title)
	in.Instructions = crud.TrimPtr(in.Instructions)
	in.AssignedOn, in.DueOn = strings.TrimSpace(in.AssignedOn), strings.TrimSpace(in.DueOn)
	in.AssignmentType = defaulted(in.AssignmentType, "homework")
	in.Lifecycle = defaulted(in.Lifecycle, "draft")
	in.Status = defaulted(in.Status, "active")
	refs.Require(&errs, "classSectionId", "a class section", in.ClassSectionID)
	refs.Require(&errs, "subjectId", "a subject", in.SubjectID)
	refs.Require(&errs, "teacherId", "a teacher", in.TeacherID)
	errs.Required("title", "title", in.Title, 200)
	errs.Optional("instructions", "instructions", in.Instructions, 4000)
	errs.Choice("assignmentType", in.AssignmentType, Types...)
	errs.Choice("lifecycle", in.Lifecycle, Lifecycles...)
	errs.Choice("status", in.Status, "active", "inactive")
	_, aerr := time.Parse(crud.DateLayout, in.AssignedOn)
	_, derr := time.Parse(crud.DateLayout, in.DueOn)
	if aerr != nil {
		errs.Add("assignedOn", "invalid_date", "Enter the assigned date as YYYY-MM-DD.")
	}
	if derr != nil {
		errs.Add("dueOn", "invalid_date", "Enter the due date as YYYY-MM-DD.")
	}
	if aerr == nil && derr == nil && in.DueOn < in.AssignedOn {
		errs.Add("dueOn", "before_assigned", "The due date cannot be before the assigned date.")
	}
	if m := in.MaxScore; m != nil && (*m <= 0 || *m > MaxScore || !TwoDecimals(*m)) {
		errs.Add("maxScore", "out_of_range", "The maximum score must be above 0 and at most 99999.99, with at most two decimals.")
	}
	return in, errs.OrNil()
}

func defaulted(v, def string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return def
	}
	return v
}

// InScope reports whether the caller may work on the class section (a class_section_mappings id): always when the
// caller is not limited to class sections, otherwise only for one of their own.
func InScope(ctx context.Context, classSectionID string) bool {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return true
	}
	for _, id := range ids {
		if strings.EqualFold(id, classSectionID) {
			return true
		}
	}
	return false
}

// restrict is the list condition for a caller limited to class sections.
func restrict(ctx context.Context) (resource.Cond, bool) {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return resource.Cond{}, false
	}
	return resource.Cond{SQL: "class_section_id::text = ANY(?)", Args: []any{ids}}, true
}

type current struct {
	classSectionID, subjectID, teacherID string
	submissions                          int
	topScore                             *float64
}

// load reads what a replace is compared against, and refuses (not found) an assignment outside the caller's sections.
func load(ctx context.Context, tx pgx.Tx, id string) (current, error) {
	var c current
	err := tx.QueryRow(ctx, `SELECT class_section_id::text, subject_id::text, teacher_id::text,
		(SELECT count(*)::int FROM assignment_submissions x WHERE x.tenant_id = a.tenant_id AND x.assignment_id = a.id AND x.deleted_at IS NULL),
		(SELECT max(x.obtained_score)::float8 FROM assignment_submissions x WHERE x.tenant_id = a.tenant_id AND x.assignment_id = a.id AND x.deleted_at IS NULL)
		FROM assignments a WHERE a.id::text = $1 AND a.deleted_at IS NULL`, id).Scan(&c.classSectionID, &c.subjectID, &c.teacherID, &c.submissions, &c.topScore)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !InScope(ctx, c.classSectionID)) {
		return c, ErrNotFound
	}
	return c, err
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var cur current
	if id != "" {
		var err error
		if cur, err = load(ctx, tx, id); err != nil {
			return err
		}
	}
	var fe crud.FieldErrors
	// the class section: live, one of the caller's (an outside one reads exactly like a missing one), and its year
	// holds the assigned date
	var yearID string
	err := tx.QueryRow(ctx, `SELECT year_id::text FROM class_section_mappings WHERE id::text = $1 AND deleted_at IS NULL`, in.ClassSectionID).Scan(&yearID)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && !InScope(ctx, in.ClassSectionID)):
		fe.Add("classSectionId", "not_found", "This class section does not exist.")
	case err != nil:
		return err
	default:
		start, end, err := yearcheck.Dates(ctx, tx, yearID)
		if err != nil {
			return err
		}
		if in.AssignedOn < start || in.AssignedOn > end {
			fe.Add("assignedOn", "outside_year", "The assigned date must be inside the academic year ("+start+" to "+end+").")
		}
	}
	if id != "" && cur.submissions > 0 && !strings.EqualFold(cur.classSectionID, in.ClassSectionID) {
		fe.Add("classSectionId", "has_submissions", "Submissions are recorded for this assignment, so its class section cannot change.")
	}
	if in.MaxScore == nil && cur.topScore != nil {
		fe.Add("maxScore", "has_scores", "Scores are recorded for this assignment, so it needs a maximum score.")
	} else if in.MaxScore != nil && cur.topScore != nil && *cur.topScore > *in.MaxScore {
		fe.Add("maxScore", "below_scores", "A recorded score is above this maximum.")
	}
	// a subject or teacher kept from before stays valid after it is deactivated; a new choice must be active
	if !strings.EqualFold(cur.subjectID, in.SubjectID) {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subjects WHERE id::text = $1 AND deleted_at IS NULL AND status = 'active')`, in.SubjectID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			fe.Add("subjectId", "not_found", "This subject does not exist or is inactive.")
		}
	}
	if !strings.EqualFold(cur.teacherID, in.TeacherID) {
		ok, err := colleagues.Is(ctx, tx, in.TeacherID)
		if err != nil {
			return err
		}
		if !ok {
			fe.Add("teacherId", "not_found", "This person is not an active staff member of this institute.")
		}
	}
	return fe.OrNil()
}

var spec = resource.Spec[Assignment, Input]{
	Table: t, Action: "assignments", ResourceType: "assignment",
	Columns: columns, Scan: scan, ID: func(a Assignment) string { return a.ID },
	WriteColumns: []string{"class_section_id", "subject_id", "teacher_id", "title", "assignment_type", "instructions", "assigned_on", "due_on",
		"max_score", "allow_late", "allow_changes", "lifecycle", "status"},
	Args: func(in Input) []any {
		return []any{in.ClassSectionID, in.SubjectID, in.TeacherID, in.Title, in.AssignmentType, in.Instructions, in.AssignedOn, in.DueOn,
			in.MaxScore, in.AllowLate, in.AllowChanges, in.Lifecycle, in.Status}
	},
	SearchColumns: []string{"code", "title", subjectName},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		cur, err := load(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.submissions > 0 {
			return resource.InUseError{Message: "Submissions are recorded for this assignment. Delete them first, or mark the assignment inactive."}
		}
		return nil
	},
	Constraints: map[string]crud.FieldError{
		"assignments_tenant_id_class_section_id_fkey": {Field: "classSectionId", Code: "not_found", Message: "This class section does not exist."},
		"assignments_tenant_id_subject_id_fkey":       {Field: "subjectId", Code: "not_found", Message: "This subject does not exist or is inactive."},
		"assignments_tenant_id_teacher_id_fkey":       {Field: "teacherId", Code: "not_found", Message: "This person is not an active staff member of this institute."},
		"assignments_due_ck":                          {Field: "dueOn", Code: "before_assigned", Message: "The due date cannot be before the assigned date."},
	},
}

// Service reads and writes assignments.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Assignment, Input] {
	return resource.Store[Assignment, Input]{DB: s.DB, Spec: spec}
}

func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	eq := func(v, sql string) {
		if v != "" {
			conds = append(conds, resource.Cond{SQL: sql, Args: []any{v}})
		}
	}
	eq(f.YearID, `EXISTS (SELECT 1 FROM class_section_mappings m WHERE m.tenant_id = assignments.tenant_id AND m.id = assignments.class_section_id AND m.year_id::text = ?)`)
	eq(f.ClassSectionID, "class_section_id::text = ?")
	eq(f.SubjectID, "subject_id::text = ?")
	eq(f.TeacherID, "teacher_id::text = ?")
	eq(f.AssignmentType, "assignment_type = ?")
	eq(f.Lifecycle, "lifecycle = ?")
	eq(f.Status, "status = ?")
	eq(f.DueFrom, "due_on >= ?::date")
	eq(f.DueTo, "due_on <= ?::date")
	if f.Counted != nil {
		conds = append(conds, resource.Cond{SQL: CountedSQL("assignments") + " = ?", Args: []any{*f.Counted}})
	}
	return conds
}

// List returns one page, narrowed to the caller's class sections when they are limited to some.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Assignment], error) {
	conds := filterConds(f)
	if c, ok := restrict(ctx); ok {
		conds = append(conds, c)
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one assignment; one outside the caller's class sections is not found.
func (s Service) Get(ctx context.Context, id string) (Assignment, error) {
	var out Assignment
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out, err = s.store().GetIn(ctx, tx, id); err != nil {
			return err
		}
		if !InScope(ctx, out.ClassSectionID) {
			return ErrNotFound
		}
		return nil
	})
	return out, err
}

// Create adds an assignment.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Assignment, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an assignment's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Assignment, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an assignment that has no submissions.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
