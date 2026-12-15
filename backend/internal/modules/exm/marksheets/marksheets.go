// Package marksheets implements EXM-01 Marks Collection, first slice: the sheet of one examination and the bulk save of
// its draft marks. Submit, approve, lock and correct are EXM-06 and not built; a row that is no longer a draft is
// refused so an approval can never be overwritten. Marks follow A-30: half marks, a student is entered, absent or
// exempt, and the grade is derived from the examination's effective grade scale when the sheet is read, never stored.
// A caller limited to class sections (a teacher) reaches only the examinations of those sections; any other
// examination answers as if it did not exist. Teacher-to-subject assignment (ACA-32) is not built, so the subject is
// not narrowed.
package marksheets

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/marks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the examination does not exist or is not one of the caller's class sections.
var ErrNotFound = resource.ErrNotFound

// ErrLocked is returned when a save reaches a row that is no longer a draft.
var ErrLocked = errors.New("marksheets: the marks are no longer drafts")

// MaxRows is the most rows one save accepts.
const MaxRows = 200

// Statuses a student can have on a paper.
const (
	Entered = "entered"
	Absent  = "absent"
	Exempt  = "exempt"
)

// Examination is the paper the sheet belongs to.
type Examination struct {
	ID, Title, ExamDate, ClassName, SectionName, SubjectName string
	MaxMarks                                                 int
	PassingMarks                                             float64
	GradeScaleCode                                           *string
}

// Student is one student of the class section with their draft marks, if any.
type Student struct {
	StudentID, Name, RegistrationCode string
	RollNumber, Status, State, Grade  *string
	Marks, Percent, GradePoint        *float64
}

// Sheet is the marks sheet of one examination.
type Sheet struct {
	Examination Examination
	Students    []Student
	Editable    bool
}

// Row is one student's marks in a save.
type Row struct {
	StudentID, Status string
	Marks             *float64
}

// SaveInput saves the draft marks of one examination.
type SaveInput struct {
	ExaminationID string
	Rows          []Row
}

// Result says what a save did.
type Result struct{ Created, Updated, Unchanged int }

// Rights are what the caller's permissions allow; the API fills them in.
type Rights struct{ Create bool }

// Service reads and saves the sheets.
type Service struct{ DB tenancy.Beginner }

type exam struct {
	Examination
	mapping, yearID, classID, sectionID string
	scaleID                             *string
}

// load reads the live examination and checks it is one of the caller's class sections.
func load(ctx context.Context, tx pgx.Tx, id string) (exam, error) {
	var e exam
	err := tx.QueryRow(ctx, `SELECT e.id::text, e.title, e.exam_date::text, c.name, sc.name, sb.name, e.max_marks, e.passing_marks::float8,
			e.year_id::text, e.class_id::text, e.section_id::text,
			(SELECT m.id::text FROM class_section_mappings m WHERE m.tenant_id = e.tenant_id AND m.year_id = e.year_id AND m.class_id = e.class_id
				AND m.section_id = e.section_id AND m.deleted_at IS NULL),
			g.id::text, g.code
		FROM examinations e
		JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
		JOIN sections sc ON sc.tenant_id = e.tenant_id AND sc.id = e.section_id
		JOIN subjects sb ON sb.tenant_id = e.tenant_id AND sb.id = e.subject_id
		LEFT JOIN grade_scales g ON g.tenant_id = e.tenant_id AND g.deleted_at IS NULL AND g.id = COALESCE(e.grade_scale_id,
			(SELECT t.grade_scale_id FROM examination_types t WHERE t.tenant_id = e.tenant_id AND t.id = e.examination_type_id))
		WHERE e.id::text = $1 AND e.deleted_at IS NULL`, id).
		Scan(&e.ID, &e.Title, &e.ExamDate, &e.ClassName, &e.SectionName, &e.SubjectName, &e.MaxMarks, &e.PassingMarks,
			&e.yearID, &e.classID, &e.sectionID, &e.mapping, &e.scaleID, &e.GradeScaleCode)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	if ids, limited := scope.ClassSections(ctx); limited {
		ok := false
		for _, m := range ids {
			ok = ok || m == e.mapping
		}
		if !ok {
			return e, ErrNotFound
		}
	}
	return e, nil
}

type band struct {
	grade    string
	min, max int
	point    *float64
}

func bands(ctx context.Context, tx pgx.Tx, scaleID *string) ([]band, error) {
	if scaleID == nil {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT grade, min_percent, max_percent, grade_point::float8 FROM grade_scale_bands
		WHERE scale_id::text = $1 AND deleted_at IS NULL ORDER BY min_percent DESC, id`, *scaleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []band
	for rows.Next() {
		var b band
		if err := rows.Scan(&b.grade, &b.min, &b.max, &b.point); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// gradeOf finds the band holding the percentage (basis points, both ends included); the highest band wins an overlap.
func gradeOf(bs []band, marksV float64, maxMarks int) (percent float64, g *string, point *float64) {
	bp := int(math.Round(marksV * 10000 / float64(maxMarks)))
	percent = float64(bp) / 100
	for _, b := range bs {
		if bp >= b.min && bp <= b.max {
			grade := b.grade
			return percent, &grade, b.point
		}
	}
	return percent, nil, nil
}

// Get returns the sheet. The read is audited: marks are a child's results.
func (s Service) Get(ctx context.Context, a audit.Actor, examinationID string, r Rights) (Sheet, error) {
	var out Sheet
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		e, err := load(ctx, tx, examinationID)
		if err != nil {
			return err
		}
		bs, err := bands(ctx, tx, e.scaleID)
		if err != nil {
			return err
		}
		out = Sheet{Examination: e.Examination, Students: []Student{}, Editable: r.Create}
		rows, err := tx.Query(ctx, `SELECT st.id::text, btrim(st.first_name || ' ' || COALESCE(st.middle_name || ' ', '') || COALESCE(st.last_name, '')),
				st.registration_code, en.roll_number, m.status, m.marks::float8, m.state
			FROM student_enrollments en
			JOIN students st ON st.tenant_id = en.tenant_id AND st.id = en.student_id AND st.deleted_at IS NULL
			LEFT JOIN exam_marks m ON m.tenant_id = en.tenant_id AND m.student_id = en.student_id AND m.examination_id::text = $4
			WHERE en.year_id::text = $1 AND en.class_id::text = $2 AND en.section_id::text = $3 AND en.status = 'enrolled' AND en.deleted_at IS NULL
			ORDER BY NULLIF(regexp_replace(en.roll_number, '\D', '', 'g'), '')::numeric NULLS LAST, en.roll_number NULLS LAST, 2, st.id`,
			e.yearID, e.classID, e.sectionID, e.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st Student
			if err := rows.Scan(&st.StudentID, &st.Name, &st.RegistrationCode, &st.RollNumber, &st.Status, &st.Marks, &st.State); err != nil {
				return err
			}
			if st.Marks != nil {
				p, g, pt := gradeOf(bs, *st.Marks, e.MaxMarks)
				st.Percent, st.Grade, st.GradePoint = &p, g, pt
			}
			if st.State != nil && *st.State != "draft" {
				out.Editable = false
			}
			out.Students = append(out.Students, st)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.Record(ctx, tx, a, audit.Entry{Action: "marks_collection.view", ResourceType: "examination", ResourceID: e.ID,
			After: map[string]any{"students": len(out.Students)}})
	})
	return out, err
}

type snap struct {
	Status string   `json:"status"`
	Marks  *float64 `json:"marks"`
}

// Save writes the draft marks of one examination, all or nothing. A student not listed keeps what they have; saving
// the same rows twice changes nothing.
func (s Service) Save(ctx context.Context, a audit.Actor, in SaveInput) (Result, error) {
	if len(in.Rows) == 0 || len(in.Rows) > MaxRows {
		return Result{}, crud.FieldErrors{{Field: "rows", Code: "invalid_count", Message: fmt.Sprintf("Send between 1 and %d rows.", MaxRows)}}
	}
	var fe crud.FieldErrors
	seen := map[string]bool{}
	for i := range in.Rows {
		r := &in.Rows[i]
		r.StudentID, r.Status = strings.TrimSpace(r.StudentID), strings.TrimSpace(r.Status)
		key := "rows[" + r.StudentID + "]."
		if seen[r.StudentID] {
			fe.Add(key+"studentId", "duplicate_student", "This student is listed twice.")
		}
		seen[r.StudentID] = true
		switch {
		case r.Status != Entered && r.Status != Absent && r.Status != Exempt:
			fe.Add(key+"status", "invalid_status", "Use entered, absent or exempt.")
		case r.Status == Entered && r.Marks == nil:
			fe.Add(key+"marks", "marks_required", "Enter the marks, or mark the student absent or exempt.")
		case r.Status != Entered && r.Marks != nil:
			fe.Add(key+"marks", "marks_not_allowed", "An absent or exempt student has no marks.")
		}
	}
	if err := fe.OrNil(); err != nil {
		return Result{}, err
	}
	var out Result
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		e, err := load(ctx, tx, in.ExaminationID)
		if err != nil {
			return err
		}
		ids, stat, val := make([]string, len(in.Rows)), make([]string, len(in.Rows)), make([]*float64, len(in.Rows))
		var fe crud.FieldErrors
		for i, r := range in.Rows {
			ids[i], stat[i], val[i] = r.StudentID, r.Status, r.Marks
			if r.Marks != nil {
				v := marks.Entered(&fe, "rows["+r.StudentID+"].marks", *r.Marks, e.MaxMarks)
				val[i] = &v
			}
		}
		enrolled := map[string]bool{}
		rows, err := tx.Query(ctx, `SELECT student_id::text FROM student_enrollments WHERE student_id::text = ANY($4) AND year_id::text = $1
			AND class_id::text = $2 AND section_id::text = $3 AND status = 'enrolled' AND deleted_at IS NULL`, e.yearID, e.classID, e.sectionID, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			enrolled[id] = true
		}
		rows.Close()
		for _, id := range ids {
			if !enrolled[id] {
				fe.Add("rows["+id+"].studentId", "not_in_section", "This student is not enrolled in this examination's class section for the year.")
			}
		}
		if err := fe.OrNil(); err != nil {
			return err
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		// take turns when two people save the same sheet
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "exam_marks|"+tn.ID+"|"+e.ID); err != nil {
			return err
		}
		before := map[string]snap{}
		brows, err := tx.Query(ctx, `SELECT student_id::text, status, marks::float8, state FROM exam_marks WHERE examination_id::text = $1 AND student_id::text = ANY($2)`, e.ID, ids)
		if err != nil {
			return err
		}
		locked := false
		for brows.Next() {
			var id, state string
			var sn snap
			if err := brows.Scan(&id, &sn.Status, &sn.Marks, &state); err != nil {
				return err
			}
			before[id] = sn
			locked = locked || state != "draft"
		}
		brows.Close()
		if locked {
			return ErrLocked
		}
		trows, err := tx.Query(ctx, `INSERT INTO exam_marks AS m (tenant_id, examination_id, student_id, status, marks, created_by, updated_by)
			SELECT $1::uuid, $2::uuid, s.student_id, s.status, s.marks::numeric(6, 2), $3::uuid, $3::uuid
			FROM unnest($4::uuid[], $5::text[], $6::float8[]) AS s(student_id, status, marks)
			ON CONFLICT (tenant_id, examination_id, student_id) DO UPDATE SET status = EXCLUDED.status, marks = EXCLUDED.marks, updated_by = EXCLUDED.updated_by
			WHERE m.state = 'draft' AND (m.status, m.marks) IS DISTINCT FROM (EXCLUDED.status, EXCLUDED.marks)
			RETURNING student_id::text, (xmax = 0)`, tn.ID, e.ID, a.UserID, ids, stat, val)
		if err != nil {
			return err
		}
		changed := map[string]bool{}
		for trows.Next() {
			var id string
			var inserted bool
			if err := trows.Scan(&id, &inserted); err != nil {
				return err
			}
			changed[id] = true
			if inserted {
				out.Created++
			} else {
				out.Updated++
			}
		}
		trows.Close()
		if err := trows.Err(); err != nil {
			return err
		}
		out.Unchanged = len(in.Rows) - out.Created - out.Updated
		was, now := map[string]snap{}, map[string]snap{}
		for i, id := range ids {
			if changed[id] {
				if b, ok := before[id]; ok {
					was[id] = b
				}
				now[id] = snap{Status: stat[i], Marks: val[i]}
			}
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "marks_collection.save", ResourceType: "examination", ResourceID: e.ID, Before: was, After: now})
	})
	return out, err
}
