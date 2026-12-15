// Package submissions implements ASG-03 Assignment Submissions: a student's work for one assignment, as the school
// records it. A score and remarks about a child's work are personal data, so every list and read is audited. A
// teacher's class-section grant reaches only the submissions of assignments in its own class sections, for reads and
// writes alike; a submission's student must be enrolled in the assignment's class section.
package submissions

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/assignments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the submission does not exist in this institute or is outside the caller's sections.
var ErrNotFound = resource.ErrNotFound

// Stages are the allowed submission stages.
var Stages = []string{"submitted", "reviewed", "returned"}

// Submission is a submission as the API shows it.
type Submission struct {
	ID               string    `json:"id"`
	AssignmentID     string    `json:"assignmentId"`
	AssignmentCode   string    `json:"assignmentCode"`
	AssignmentTitle  string    `json:"assignmentTitle"`
	DueOn            string    `json:"dueOn"`
	ClassSectionID   string    `json:"classSectionId"`
	YearID           string    `json:"yearId"`
	YearCode         string    `json:"yearCode"`
	StudentID        string    `json:"studentId"`
	RegistrationCode string    `json:"registrationCode"`
	StudentName      string    `json:"studentName"`
	SubmittedOn      string    `json:"submittedOn"`
	Late             bool      `json:"late"`
	Reference        *string   `json:"reference"`
	ObtainedScore    *float64  `json:"obtainedScore"`
	Stage            string    `json:"stage"`
	Remarks          *string   `json:"remarks"`
	Text             *string   `json:"text"`
	Source           string    `json:"source"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// Input is what create and replace accept. The assignment and the student are fixed once the submission exists.
type Input struct {
	AssignmentID  string
	StudentID     string
	SubmittedOn   string
	Reference     *string
	ObtainedScore *float64
	Stage         string
	Remarks       *string
}

// Filter narrows a list. SubjectID, DueFrom, DueTo and Counted apply to the submission's assignment, as in the
// assignments list, so a drill-down from assignment insights lists exactly what a figure counts.
type Filter struct {
	AssignmentID, StudentID, YearID, ClassSectionID, Stage string
	SubjectID, DueFrom, DueTo                              string
	Late, Counted                                          *bool
}

const t = "assignment_submissions"

// asg reads one value of the submission's assignment (aliased a); join adds the tables expr needs.
func asg(expr, join string) string {
	return `(SELECT ` + expr + ` FROM assignments a ` + join + ` WHERE a.tenant_id = assignment_submissions.tenant_id AND a.id = assignment_submissions.assignment_id)`
}

func student(expr string) string {
	return `(SELECT ` + expr + ` FROM students x WHERE x.tenant_id = assignment_submissions.tenant_id AND x.id = assignment_submissions.student_id)`
}

const yearJoin = "JOIN class_section_mappings m ON m.tenant_id = a.tenant_id AND m.id = a.class_section_id"

var (
	studentName      = student("btrim(x.first_name || ' ' || COALESCE(x.last_name, ''))")
	registrationCode = student("x.registration_code")
	assignmentCode   = asg("a.code", "")
	assignmentTitle  = asg("a.title", "")
	lateExpr         = "(submitted_on > " + asg("a.due_on", "") + ")"
)

var columns = `id::text, assignment_id::text, ` + assignmentCode + `, ` + assignmentTitle + `, ` + asg("a.due_on::text", "") + `,
	` + asg("a.class_section_id::text", "") + `, ` + asg("m.year_id::text", yearJoin) + `,
	` + asg("y.code", yearJoin+" JOIN academic_years y ON y.tenant_id = m.tenant_id AND y.id = m.year_id") + `,
	student_id::text, ` + registrationCode + `, ` + studentName + `, submitted_on::text, ` + lateExpr + `,
	reference, obtained_score::float8, stage, remarks, content, source, created_at, updated_at`

func scan(r resource.Scanner) (Submission, error) {
	var s Submission
	err := r.Scan(&s.ID, &s.AssignmentID, &s.AssignmentCode, &s.AssignmentTitle, &s.DueOn, &s.ClassSectionID, &s.YearID, &s.YearCode,
		&s.StudentID, &s.RegistrationCode, &s.StudentName, &s.SubmittedOn, &s.Late, &s.Reference, &s.ObtainedScore, &s.Stage, &s.Remarks,
		&s.Text, &s.Source, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"submittedOn": "submitted_on", "studentName": "lower(" + studentName + ")", "assignmentCode": "lower(" + assignmentCode + ")",
	"stage": "stage", "createdAt": "created_at"}

// DefaultSort shows the latest submission first.
const DefaultSort = "-submittedOn"

// india is the school's clock: "today" is the date in India.
var india = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// Today returns today's date in India; tests may replace it.
var Today = func() string { return time.Now().In(india).Format(crud.DateLayout) }

// Normalise trims, defaults and validates one submission on its own; the assignment and student are checked in check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.AssignmentID, in.StudentID, in.SubmittedOn = strings.TrimSpace(in.AssignmentID), strings.TrimSpace(in.StudentID), strings.TrimSpace(in.SubmittedOn)
	in.Reference, in.Remarks = crud.TrimPtr(in.Reference), crud.TrimPtr(in.Remarks)
	in.Stage = strings.ToLower(strings.TrimSpace(in.Stage))
	if in.Stage == "" {
		in.Stage = "submitted"
	}
	refs.Require(&errs, "assignmentId", "an assignment", in.AssignmentID)
	refs.Require(&errs, "studentId", "a student", in.StudentID)
	errs.Optional("reference", "reference", in.Reference, 500)
	errs.Optional("remarks", "remarks", in.Remarks, 1000)
	errs.Choice("stage", in.Stage, Stages...)
	if _, err := time.Parse(crud.DateLayout, in.SubmittedOn); err != nil {
		errs.Add("submittedOn", "invalid_date", "Enter the submission date as YYYY-MM-DD.")
	} else if in.SubmittedOn > Today() {
		errs.Add("submittedOn", "in_future", "The submission date cannot be after today.")
	}
	if v := in.ObtainedScore; v != nil && (*v < 0 || *v > assignments.MaxScore || !assignments.TwoDecimals(*v)) {
		errs.Add("obtainedScore", "out_of_range", "The score must be between 0 and 99999.99, with at most two decimals.")
	}
	return in, errs.OrNil()
}

// restrict is the read condition for a caller limited to class sections: submissions to assignments of those sections.
func restrict(ctx context.Context) (resource.Cond, bool) {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return resource.Cond{}, false
	}
	return resource.Cond{SQL: `EXISTS (SELECT 1 FROM assignments a WHERE a.tenant_id = assignment_submissions.tenant_id
		AND a.id = assignment_submissions.assignment_id AND a.class_section_id::text = ANY(?))`, Args: []any{ids}}, true
}

// load returns the submission's assignment and student, and refuses (not found) one outside the caller's sections.
func load(ctx context.Context, tx pgx.Tx, id string) (assignmentID, studentID string, err error) {
	var section string
	err = tx.QueryRow(ctx, `SELECT s.assignment_id::text, s.student_id::text, a.class_section_id::text FROM assignment_submissions s
		JOIN assignments a ON a.tenant_id = s.tenant_id AND a.id = s.assignment_id
		WHERE s.id::text = $1 AND s.deleted_at IS NULL`, id).Scan(&assignmentID, &studentID, &section)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !assignments.InScope(ctx, section)) {
		return "", "", ErrNotFound
	}
	return assignmentID, studentID, err
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var fe crud.FieldErrors
	if id != "" {
		curAssignment, curStudent, err := load(ctx, tx, id)
		if err != nil {
			return err
		}
		if !strings.EqualFold(curAssignment, in.AssignmentID) {
			fe.Add("assignmentId", "cannot_change", "The assignment of a submission cannot change. Record a new submission instead.")
		}
		if !strings.EqualFold(curStudent, in.StudentID) {
			fe.Add("studentId", "cannot_change", "The student of a submission cannot change. Record a new submission instead.")
		}
		if len(fe) > 0 {
			return fe
		}
	}
	// the assignment: live and in one of the caller's class sections; one outside reads exactly like a missing one
	var section, assignedOn, lifecycle string
	var maxScore *float64
	err := tx.QueryRow(ctx, `SELECT class_section_id::text, assigned_on::text, lifecycle, max_score::float8 FROM assignments
		WHERE id::text = $1 AND deleted_at IS NULL`, in.AssignmentID).Scan(&section, &assignedOn, &lifecycle, &maxScore)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !assignments.InScope(ctx, section)) {
		fe.Add("assignmentId", "not_found", "This assignment does not exist.")
		return fe
	}
	if err != nil {
		return err
	}
	if id == "" && lifecycle == "draft" {
		fe.Add("assignmentId", "draft", "This assignment is still a draft. Publish it before recording submissions.")
	}
	// a new submission's student must be enrolled in the assignment's class section now; a kept one may have left since
	if id == "" {
		var enrolled bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM student_enrollments se
			JOIN class_section_mappings m ON m.tenant_id = se.tenant_id AND m.year_id = se.year_id AND m.class_id = se.class_id AND m.section_id = se.section_id
			JOIN students st ON st.tenant_id = se.tenant_id AND st.id = se.student_id AND st.deleted_at IS NULL
			WHERE m.id::text = $1 AND se.student_id::text = $2 AND se.status = 'enrolled' AND se.deleted_at IS NULL)`, section, in.StudentID).Scan(&enrolled); err != nil {
			return err
		}
		if !enrolled {
			fe.Add("studentId", "not_in_section", "This student is not enrolled in the assignment's class section.")
		}
	}
	if in.SubmittedOn < assignedOn {
		fe.Add("submittedOn", "before_assigned", "The submission date cannot be before the assignment was set ("+assignedOn+").")
	}
	if in.ObtainedScore != nil {
		switch {
		case maxScore == nil:
			fe.Add("obtainedScore", "not_scored", "This assignment has no maximum score, so a score cannot be recorded.")
		case *in.ObtainedScore > *maxScore:
			fe.Add("obtainedScore", "above_max", "The score cannot be above the assignment's maximum score.")
		}
	}
	return fe.OrNil()
}

var spec = resource.Spec[Submission, Input]{
	Table: t, Action: "assignment_submissions", ResourceType: "assignment_submission",
	Columns: columns, Scan: scan, ID: func(s Submission) string { return s.ID },
	WriteColumns: []string{"assignment_id", "student_id", "submitted_on", "reference", "obtained_score", "stage", "remarks"},
	Args: func(in Input) []any {
		return []any{in.AssignmentID, in.StudentID, in.SubmittedOn, in.Reference, in.ObtainedScore, in.Stage, in.Remarks}
	},
	SearchColumns: []string{registrationCode, studentName, assignmentCode, assignmentTitle},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		_, _, err := load(ctx, tx, id)
		return err
	},
	Restrict: restrict,
	Constraints: map[string]crud.FieldError{
		"assignment_submissions_one_uq":                       {Field: "studentId", Code: "already_submitted", Message: "A submission is already recorded for this student and assignment."},
		"assignment_submissions_tenant_id_assignment_id_fkey": {Field: "assignmentId", Code: "not_found", Message: "This assignment does not exist."},
		"assignment_submissions_tenant_id_student_id_fkey":    {Field: "studentId", Code: "not_in_section", Message: "This student is not enrolled in the assignment's class section."},
	},
}

// Service reads and writes submissions.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Submission, Input] {
	return resource.Store[Submission, Input]{DB: s.DB, Spec: spec}
}

func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	eq := func(v, sql string) {
		if v != "" {
			conds = append(conds, resource.Cond{SQL: sql, Args: []any{v}})
		}
	}
	eq(f.AssignmentID, "assignment_id::text = ?")
	eq(f.StudentID, "student_id::text = ?")
	eq(f.ClassSectionID, `EXISTS (SELECT 1 FROM assignments a WHERE a.tenant_id = assignment_submissions.tenant_id AND a.id = assignment_submissions.assignment_id AND a.class_section_id::text = ?)`)
	eq(f.YearID, `EXISTS (SELECT 1 FROM assignments a `+yearJoin+` WHERE a.tenant_id = assignment_submissions.tenant_id AND a.id = assignment_submissions.assignment_id AND m.year_id::text = ?)`)
	eq(f.Stage, "stage = ?")
	eq(f.SubjectID, asg("a.subject_id::text", "")+" = ?")
	eq(f.DueFrom, asg("a.due_on", "")+" >= ?::date")
	eq(f.DueTo, asg("a.due_on", "")+" <= ?::date")
	if f.Counted != nil {
		conds = append(conds, resource.Cond{SQL: asg(assignments.CountedSQL("a"), "") + " = ?", Args: []any{*f.Counted}})
	}
	if f.Late != nil {
		conds = append(conds, resource.Cond{SQL: lateExpr + " = ?", Args: []any{*f.Late}})
	}
	return conds
}

// ListAudited returns one page. The read is audited with the paging and filters, never the search text (a child's name).
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Submission], error) {
	meta := map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "assignmentId": f.AssignmentID, "studentId": f.StudentID,
		"classSectionId": f.ClassSectionID, "yearId": f.YearID, "stage": f.Stage, "subjectId": f.SubjectID, "dueFrom": f.DueFrom, "dueTo": f.DueTo}
	return s.store().ListAudited(ctx, a, meta, q, filterConds(f)...)
}

// View returns one submission; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Submission, error) {
	return s.store().View(ctx, a, id)
}

// Create records a submission.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Submission, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a submission's fields (not its assignment or student).
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Submission, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a submission.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
