// Package asginsights implements ASG-01 Assignment Insights: read-only figures over the assignments (ASG-02) and their
// submissions (ASG-03) of one academic year, limited to the caller's class sections when their grant is.
//
// Only counted assignments take part: published or closed, and active (assignments.CountedSQL). For each one:
//   - recipients: the students enrolled in its class section now, as the ASG-03 enrolment check defines it, plus any
//     student with a live submission who has left the section since (they were enrolled when it was recorded), so a
//     submission rate never passes 100%;
//   - submitted: its live submissions; late: those handed in after the due date; pending review: those still at stage
//     "submitted";
//   - scored: submissions with a score, counted only when the assignment has a maximum score; the average score is
//     the mean of score / maximum over them.
//
// Drafts per teacher (founder answer A-39 d): a school-wide caller also sees, on each teacher's slice, how many active
// draft assignments that teacher has for the same year and filters; a teacher with drafts only gets a slice with zero
// figures. A caller limited to class sections gets no draft count (nil).
//
// The rates are basis points, truncated (5000 = 50%), and null when there is nothing to divide by. Every slice and the
// totals are sums of the same per-assignment rows, so a class section's figures add up to the school's. Worked out on
// each request (no cache yet).
package asginsights

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/assignments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// RecentLimit is how many assignments the dashboard lists, latest due first.
const RecentLimit = 10

// Query is what the caller asks for. YearID empty means the current year; the others are optional.
type Query struct {
	YearID, From, To, ClassSectionID, SubjectID string
}

// Figures are the counts of one slice and the rates worked out from them.
type Figures struct {
	Assignments, Recipients, Submitted, Late, PendingReview, Scored int
	scoreSum                                                        float64 // sum of score / maximum over Scored
}

// SubmissionBp is submitted / recipients in basis points, or nil when there are no recipients.
func (f Figures) SubmissionBp() *int {
	if f.Recipients == 0 {
		return nil
	}
	v := f.Submitted * 10000 / f.Recipients
	return &v
}

// AverageScoreBp is the mean of score / maximum over scored submissions in basis points, or nil when none is scored.
func (f Figures) AverageScoreBp() *int {
	if f.Scored == 0 {
		return nil
	}
	v := int(f.scoreSum / float64(f.Scored) * 10000)
	return &v
}

func (f *Figures) add(o Figures) {
	f.Assignments += o.Assignments
	f.Recipients += o.Recipients
	f.Submitted += o.Submitted
	f.Late += o.Late
	f.PendingReview += o.PendingReview
	f.Scored += o.Scored
	f.scoreSum += o.scoreSum
}

// Slice is the figures of one class section, teacher, subject or month. Drafts is set on teacher slices for school-wide
// callers only, and nil otherwise.
type Slice struct {
	ID, Name string
	Figures
	Drafts *int
}

// Progress is one assignment and its figures.
type Progress struct {
	ID, Code, Title, DueOn, Lifecycle                string
	ClassName, SectionName, SubjectName, TeacherName string
	Figures
}

// Dashboard is what the insights screen shows.
type Dashboard struct {
	YearID, YearName                     string
	From, To                             string // as asked; empty when not
	Figures                              Figures
	ByClassSection, ByTeacher, BySubject []Slice
	Recent                               []Progress
}

// Trend is the figures by the month assignments were due (YYYY-MM), oldest first; only months with assignments.
type Trend struct {
	YearID, YearName string
	Months           []Slice
}

// Service computes the figures.
type Service struct{ DB tenancy.Beginner }

func normalise(q Query) error {
	var fe crud.FieldErrors
	_, e1 := time.Parse(crud.DateLayout, q.From)
	_, e2 := time.Parse(crud.DateLayout, q.To)
	if q.From != "" && e1 != nil {
		fe.Add("from", "invalid_date", "Enter the start date as YYYY-MM-DD.")
	}
	if q.To != "" && e2 != nil {
		fe.Add("to", "invalid_date", "Enter the end date as YYYY-MM-DD.")
	}
	if q.From != "" && q.To != "" && e1 == nil && e2 == nil && q.To < q.From {
		fe.Add("to", "before_from", "The end date cannot be before the start date.")
	}
	return fe.OrNil()
}

// resolveYear returns the given year, or the current one when yearID is empty.
func resolveYear(ctx context.Context, tx pgx.Tx, yearID string) (string, string, error) {
	var id, name string
	err := tx.QueryRow(ctx, `SELECT id::text, name FROM academic_years WHERE deleted_at IS NULL AND (($1 <> '' AND id::text = $1) OR ($1 = '' AND is_current))`, yearID).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		if yearID == "" {
			return "", "", crud.FieldErrors{{Field: "yearId", Code: "required", Message: "No academic year is current. Choose one."}}
		}
		return "", "", crud.FieldErrors{{Field: "yearId", Code: "not_found", Message: "This academic year does not exist."}}
	}
	return id, name, err
}

type row struct {
	Progress
	sectionID, teacherID, subjectID string
	month                           string
}

// perAssignment is one row per counted assignment of the year, narrowed by the filters and the caller's class sections,
// with its figures. $1 year, $2 from, $3 to, $4 class section, $5 subject, $6 limited, $7 mapping ids. Ordered by class
// (display order), section, then latest due first.
var perAssignment = `WITH a AS (
	SELECT a.id, a.tenant_id, a.code, a.title, a.due_on, a.lifecycle, a.class_section_id, a.teacher_id, a.subject_id, a.max_score,
		m.year_id, m.class_id, m.section_id
	FROM assignments a JOIN class_section_mappings m ON m.tenant_id = a.tenant_id AND m.id = a.class_section_id
	WHERE a.deleted_at IS NULL AND ` + assignments.CountedSQL("a") + ` AND m.year_id::text = $1
		AND ($2 = '' OR a.due_on >= $2::date) AND ($3 = '' OR a.due_on <= $3::date)
		AND ($4 = '' OR a.class_section_id::text = $4) AND ($5 = '' OR a.subject_id::text = $5)
		AND (NOT $6 OR a.class_section_id::text = ANY($7::text[])))
SELECT a.id::text, a.code, a.title, a.due_on::text, a.lifecycle, c.name, sc.name, s.name, u.display_name,
	a.class_section_id::text, a.teacher_id::text, a.subject_id::text, to_char(a.due_on, 'YYYY-MM'),
	(SELECT count(*)::int FROM (
		SELECT se.student_id FROM student_enrollments se
		JOIN students st ON st.tenant_id = se.tenant_id AND st.id = se.student_id AND st.deleted_at IS NULL
		WHERE se.tenant_id = a.tenant_id AND se.year_id = a.year_id AND se.class_id = a.class_id AND se.section_id = a.section_id
			AND se.status = 'enrolled' AND se.deleted_at IS NULL
		UNION
		SELECT x.student_id FROM assignment_submissions x WHERE x.tenant_id = a.tenant_id AND x.assignment_id = a.id AND x.deleted_at IS NULL) r),
	count(x.id)::int,
	count(x.id) FILTER (WHERE x.submitted_on > a.due_on)::int,
	count(x.id) FILTER (WHERE x.stage = 'submitted')::int,
	count(x.id) FILTER (WHERE x.obtained_score IS NOT NULL AND a.max_score IS NOT NULL)::int,
	COALESCE(sum(x.obtained_score / a.max_score) FILTER (WHERE x.obtained_score IS NOT NULL AND a.max_score IS NOT NULL), 0)::float8
FROM a
JOIN classes c ON c.tenant_id = a.tenant_id AND c.id = a.class_id
JOIN sections sc ON sc.tenant_id = a.tenant_id AND sc.id = a.section_id
JOIN subjects s ON s.tenant_id = a.tenant_id AND s.id = a.subject_id
JOIN users u ON u.tenant_id = a.tenant_id AND u.id = a.teacher_id
LEFT JOIN assignment_submissions x ON x.tenant_id = a.tenant_id AND x.assignment_id = a.id AND x.deleted_at IS NULL
GROUP BY a.id, a.tenant_id, a.code, a.title, a.due_on, a.lifecycle, a.class_section_id, a.teacher_id, a.subject_id, a.max_score,
	a.year_id, a.class_id, a.section_id, c.display_order, c.name, sc.name, s.name, u.display_name
ORDER BY c.display_order, c.name, sc.name, a.due_on DESC, a.code DESC`

// draftsPerTeacher counts the live, active drafts of the year per teacher, with the same filters as perAssignment ($1
// year, $2 from, $3 to, $4 class section, $5 subject). Only run for school-wide callers.
const draftsPerTeacher = `SELECT a.teacher_id::text, u.display_name, count(*)::int
FROM assignments a
JOIN class_section_mappings m ON m.tenant_id = a.tenant_id AND m.id = a.class_section_id
JOIN users u ON u.tenant_id = a.tenant_id AND u.id = a.teacher_id
WHERE a.deleted_at IS NULL AND a.lifecycle = 'draft' AND a.status = 'active' AND m.year_id::text = $1
	AND ($2 = '' OR a.due_on >= $2::date) AND ($3 = '' OR a.due_on <= $3::date)
	AND ($4 = '' OR a.class_section_id::text = $4) AND ($5 = '' OR a.subject_id::text = $5)
GROUP BY a.teacher_id, u.display_name`

// loaded is what load read: the year, the per-assignment rows and, when asked for a school-wide caller, the drafts per
// teacher (nil for a caller limited to class sections).
type loaded struct {
	yearID, yearName string
	rows             []row
	drafts           []Slice
}

// load returns the year and the per-assignment rows for the query, and the drafts per teacher when withDrafts is set and
// the caller is not limited to class sections.
func (s Service) load(ctx context.Context, q Query, withDrafts bool) (loaded, error) {
	var out loaded
	if err := normalise(q); err != nil {
		return out, err
	}
	ids, limited := scope.ClassSections(ctx)
	if ids == nil {
		ids = []string{}
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out.yearID, out.yearName, err = resolveYear(ctx, tx, q.YearID); err != nil {
			return err
		}
		rs, err := tx.Query(ctx, perAssignment, out.yearID, q.From, q.To, q.ClassSectionID, q.SubjectID, limited, ids)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			p := &r.Progress
			if err := rs.Scan(&p.ID, &p.Code, &p.Title, &p.DueOn, &p.Lifecycle, &p.ClassName, &p.SectionName, &p.SubjectName, &p.TeacherName,
				&r.sectionID, &r.teacherID, &r.subjectID, &r.month,
				&p.Recipients, &p.Submitted, &p.Late, &p.PendingReview, &p.Scored, &p.scoreSum); err != nil {
				return err
			}
			p.Assignments = 1
			out.rows = append(out.rows, r)
		}
		if err := rs.Err(); err != nil || !withDrafts || limited {
			return err
		}
		rs.Close()
		ds, err := tx.Query(ctx, draftsPerTeacher, out.yearID, q.From, q.To, q.ClassSectionID, q.SubjectID)
		if err != nil {
			return err
		}
		defer ds.Close()
		out.drafts = []Slice{}
		for ds.Next() {
			var d Slice
			d.Drafts = new(int)
			if err := ds.Scan(&d.ID, &d.Name, d.Drafts); err != nil {
				return err
			}
			out.drafts = append(out.drafts, d)
		}
		return ds.Err()
	})
	return out, err
}

// withDrafts sets each teacher slice's draft count (0 when none) and adds a slice for each teacher with drafts only.
// drafts nil (a caller limited to class sections) leaves the slices without a count.
func withDrafts(teachers, drafts []Slice) []Slice {
	if drafts == nil {
		return teachers
	}
	at := make(map[string]int, len(teachers))
	for i := range teachers {
		at[teachers[i].ID] = i
		teachers[i].Drafts = new(int)
	}
	for _, d := range drafts {
		if i, ok := at[d.ID]; ok {
			*teachers[i].Drafts = *d.Drafts
		} else {
			teachers = append(teachers, d)
		}
	}
	return teachers
}

// group sums rows into slices keyed by key, in the order keys first appear.
func group(rows []row, key func(row) (id, name string)) []Slice {
	out := []Slice{}
	at := map[string]int{}
	for _, r := range rows {
		id, name := key(r)
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			out = append(out, Slice{ID: id, Name: name})
		}
		out[i].add(r.Figures)
	}
	return out
}

func byName(s []Slice) []Slice {
	sort.SliceStable(s, func(i, j int) bool { return s[i].Name < s[j].Name })
	return s
}

// Dashboard returns the figures of a year (the current one when YearID is empty) for the filters.
func (s Service) Dashboard(ctx context.Context, q Query) (Dashboard, error) {
	l, err := s.load(ctx, q, true)
	if err != nil {
		return Dashboard{}, err
	}
	rows := l.rows
	d := Dashboard{YearID: l.yearID, YearName: l.yearName, From: q.From, To: q.To, Recent: []Progress{}}
	for _, r := range rows {
		d.Figures.add(r.Figures)
	}
	d.ByClassSection = group(rows, func(r row) (string, string) { return r.sectionID, r.ClassName + " " + r.SectionName })
	d.ByTeacher = byName(withDrafts(group(rows, func(r row) (string, string) { return r.teacherID, r.TeacherName }), l.drafts))
	d.BySubject = byName(group(rows, func(r row) (string, string) { return r.subjectID, r.SubjectName }))
	recent := append([]row{}, rows...)
	sort.SliceStable(recent, func(i, j int) bool {
		if recent[i].DueOn != recent[j].DueOn {
			return recent[i].DueOn > recent[j].DueOn
		}
		return recent[i].Code > recent[j].Code
	})
	for i := 0; i < len(recent) && i < RecentLimit; i++ {
		d.Recent = append(d.Recent, recent[i].Progress)
	}
	return d, nil
}

// Trend returns the figures by the month assignments were due.
func (s Service) Trend(ctx context.Context, q Query) (Trend, error) {
	l, err := s.load(ctx, q, false)
	if err != nil {
		return Trend{}, err
	}
	months := group(l.rows, func(r row) (string, string) { return r.month, r.month })
	sort.SliceStable(months, func(i, j int) bool { return months[i].ID < months[j].ID })
	return Trend{YearID: l.yearID, YearName: l.yearName, Months: months}, nil
}
