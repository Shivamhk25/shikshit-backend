// Package homework implements SLF-05: a parent sees the homework of one of their children, or a student their own,
// and hands work in from home. What they hand in is the same assignment_submissions row the school's staff list shows
// (ASG-03), marked source 'family'.
//
// Rules enforced here (each has a test):
//   - the student must be one stuscope.SelfOrChildOfAccount allows, with the Students and Assignments modules on;
//     anything else, or a malformed id, is ErrNotFound, so ids cannot be probed;
//   - only live, active assignments of the child's current class section are seen, and only once published (drafts
//     never; closed ones stay readable); any other assignment is ErrNotFound;
//   - one submission per student and assignment; a new hand-in replaces the text until the teacher scores it
//     (a score or the stage "reviewed": ErrAlreadyScored); replacing needs the assignment's "allow changes" unless
//     the teacher returned the work to redo (ErrChangesNotAllowed);
//   - after the due date (India date) work is taken only when the assignment allows late work, and it is then late;
//     a closed assignment takes none (ErrClosed);
//   - every read and write is recorded in the audit trail (a child's work, score and feedback are personal data).
package homework

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Errors the handler maps to problems.
var (
	ErrNotFound          = errors.New("homework: not found")
	ErrAlreadyScored     = errors.New("homework: already scored")
	ErrChangesNotAllowed = errors.New("homework: changes not allowed")
	ErrClosed            = errors.New("homework: closed")
)

// Defaults a school may later want to change (CTO defaults, A-39): each is one value here.
const (
	// MaxText is the longest text a family may hand in.
	MaxText = 4000
	// ListLimit is how many assignments a list returns, latest due date first.
	ListLimit = 200
)

// visibleLifecycles are the assignment lifecycles a family sees; only "published" takes work.
var visibleLifecycles = []string{"published", "closed"}

// Statuses filter a list: due (nothing handed in yet), submitted (something is), all.
var Statuses = []string{"due", "submitted", "all"}

// Submission is the child's work on one assignment as the family sees it.
type Submission struct {
	Status      string // submitted | reviewed | returned
	SubmittedAt time.Time
	Late        bool
	Score       *float64
	MaxScore    *float64
	Feedback    *string
	Text        *string
}

// Assignment is one assignment as the family sees it; Instructions only in Get.
type Assignment struct {
	ID, Title, SubjectName, DueOn string
	AllowLate, AllowChanges       bool
	Instructions                  *string
	Submission                    *Submission
}

// india is the school's clock: "today" is the date in India.
var india = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// Today returns today's date in India; tests may replace it.
var Today = func() string { return time.Now().In(india).Format(crud.DateLayout) }

// Scored reports whether the teacher has scored the work, after which the family cannot replace it.
func Scored(score *float64, stage string) bool { return score != nil || stage == "reviewed" }

// MayReplace reports whether work already handed in may be replaced: the assignment allows changes, or the teacher
// returned it to redo.
func MayReplace(stage string, allowChanges bool) bool { return allowChanges || stage == "returned" }

// TakesWork reports whether the assignment takes work today: published, and not past the due date unless late work
// is allowed.
func TakesWork(lifecycle, dueOn, today string, allowLate bool) bool {
	return lifecycle == "published" && (today <= dueOn || allowLate)
}

// Service reads and writes a family's homework. Every method runs in the caller's institute (row-level security).
type Service struct{ DB tenancy.Beginner }

func ids(userID, studentID string) (string, string, bool) {
	u, err := uuid.Parse(userID)
	if err != nil {
		return "", "", false
	}
	s, err := uuid.Parse(studentID)
	if err != nil {
		return "", "", false
	}
	return u.String(), s.String(), true
}

// child reports whether the account may see the student while the Students and Assignments modules are on.
func child(ctx context.Context, tx pgx.Tx, userID, studentID string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students s WHERE s.id = $2::uuid AND s.deleted_at IS NULL
		AND (SELECT count(DISTINCT tm.module_code) FROM tenant_modules tm WHERE tm.enabled AND tm.module_code IN ('stu', 'asg')) = 2
		AND `+stuscope.SelfOrChildOfAccount("s.id", "$1")+`)`, userID, studentID).Scan(&ok)
	return ok, err
}

// section is the child's current class section: the live enrollment of the current year, else the latest by year
// start (the profile's rule, SLF-01). $1 is the student.
const section = `SELECT m.id FROM student_enrollments e
	JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id AND y.deleted_at IS NULL
	JOIN class_section_mappings m ON m.tenant_id = e.tenant_id AND m.year_id = e.year_id AND m.class_id = e.class_id
		AND m.section_id = e.section_id AND m.deleted_at IS NULL
	WHERE e.student_id = $1::uuid AND e.status = 'enrolled' AND e.deleted_at IS NULL
	ORDER BY y.is_current DESC, y.start_date DESC, e.created_at DESC LIMIT 1`

// rows reads assignments of the child's current section with the child's submission; $1 student, $2 lifecycles.
const rows = `SELECT a.id::text, a.title, sub.name, a.due_on::text, a.allow_late, a.allow_changes, a.instructions, a.max_score::float8,
		x.stage, COALESCE(x.submitted_at, x.created_at), COALESCE(x.submitted_on > a.due_on, false), x.obtained_score::float8, x.remarks, x.content
	FROM assignments a
	JOIN subjects sub ON sub.tenant_id = a.tenant_id AND sub.id = a.subject_id
	LEFT JOIN assignment_submissions x ON x.tenant_id = a.tenant_id AND x.assignment_id = a.id AND x.student_id = $1::uuid AND x.deleted_at IS NULL
	WHERE a.class_section_id = (` + section + `) AND a.deleted_at IS NULL AND a.status = 'active' AND a.lifecycle = ANY($2::text[])`

func scan(r pgx.Row) (Assignment, error) {
	var a Assignment
	var stage *string
	var at *time.Time
	var s Submission
	err := r.Scan(&a.ID, &a.Title, &a.SubjectName, &a.DueOn, &a.AllowLate, &a.AllowChanges, &a.Instructions, &s.MaxScore,
		&stage, &at, &s.Late, &s.Score, &s.Feedback, &s.Text)
	if err == nil && stage != nil {
		s.Status, s.SubmittedAt = *stage, *at
		a.Submission = &s
	}
	return a, err
}

// List returns the assignments of the child's current class section, latest due date first, and records the read.
// status is due, submitted or all ("" is all); anything else is a crud.FieldErrors.
func (s Service) List(ctx context.Context, a audit.Actor, userID, studentID, status string) ([]Assignment, error) {
	out := []Assignment{}
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		status = "all"
	}
	var errs crud.FieldErrors
	if errs.Choice("status", status, Statuses...); len(errs) > 0 {
		return out, errs
	}
	uid, sid, ok := ids(userID, studentID)
	if !ok {
		return out, ErrNotFound
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if ok, err := child(ctx, tx, uid, sid); err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		q := rows + ` AND ($3 = 'all' OR ($3 = 'due') = (x.id IS NULL)) ORDER BY a.due_on DESC, a.code DESC LIMIT $4`
		rs, err := tx.Query(ctx, q, sid, visibleLifecycles, status, ListLimit)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			v, err := scan(rs)
			if err != nil {
				return err
			}
			v.Instructions = nil
			out = append(out, v)
		}
		if err := rs.Err(); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.homework.list", ResourceType: "student", ResourceID: sid,
			After: map[string]any{"status": status, "count": len(out)}})
	})
	return out, err
}

// Get returns one assignment of the child's current class section with its instructions, and records the read.
func (s Service) Get(ctx context.Context, a audit.Actor, userID, studentID, assignmentID string) (Assignment, error) {
	var out Assignment
	uid, sid, ok := ids(userID, studentID)
	aid, err := uuid.Parse(assignmentID)
	if !ok || err != nil {
		return out, ErrNotFound
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out, err = get(ctx, tx, uid, sid, aid.String(), false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.homework.read", ResourceType: "assignment", ResourceID: out.ID,
			After: map[string]any{"studentId": sid}})
	})
	return out, err
}

func get(ctx context.Context, tx pgx.Tx, uid, sid, aid string, lock bool) (Assignment, error) {
	if ok, err := child(ctx, tx, uid, sid); err != nil || !ok {
		if err == nil {
			err = ErrNotFound
		}
		return Assignment{}, err
	}
	q := rows + ` AND a.id = $3::uuid`
	if lock {
		q += ` FOR UPDATE OF a`
	}
	v, err := scan(tx.QueryRow(ctx, q, sid, visibleLifecycles, aid))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// Submit hands in (or replaces) the child's text for one assignment and returns the assignment with the submission.
// The write is recorded in the audit trail as an assignment submission, as staff writes are.
func (s Service) Submit(ctx context.Context, a audit.Actor, userID, studentID, assignmentID, text string) (Assignment, error) {
	var out Assignment
	text = strings.TrimSpace(text)
	var errs crud.FieldErrors
	switch {
	case text == "":
		errs.Add("text", "required", "Write the work to hand in.")
	case utf8.RuneCountInString(text) > MaxText:
		errs.Add("text", "too_long", "The text can be at most 4000 characters.")
	}
	if len(errs) > 0 {
		return out, errs
	}
	uid, sid, ok := ids(userID, studentID)
	aid, err := uuid.Parse(assignmentID)
	if !ok || err != nil {
		return out, ErrNotFound
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		// the assignment row lock makes two hand-ins for the same assignment take turns, so one row per student holds
		cur, err := get(ctx, tx, uid, sid, aid.String(), true)
		if err != nil {
			return err
		}
		var lifecycle string
		if err := tx.QueryRow(ctx, `SELECT lifecycle FROM assignments WHERE id = $1::uuid`, cur.ID).Scan(&lifecycle); err != nil {
			return err
		}
		if p := cur.Submission; p != nil {
			if Scored(p.Score, p.Status) {
				return ErrAlreadyScored
			}
			if !MayReplace(p.Status, cur.AllowChanges) {
				return ErrChangesNotAllowed
			}
		}
		today := Today()
		if !TakesWork(lifecycle, cur.DueOn, today, cur.AllowLate) {
			return ErrClosed
		}
		var id string
		action := "assignment_submissions.update"
		err = tx.QueryRow(ctx, `UPDATE assignment_submissions SET content = $3, source = 'family', submitted_at = now(), submitted_on = $4::date,
				stage = 'submitted', updated_by = $5::uuid
			WHERE assignment_id = $1::uuid AND student_id = $2::uuid AND deleted_at IS NULL RETURNING id::text`,
			cur.ID, sid, text, today, uid).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			action = "assignment_submissions.create"
			t, _ := tenancy.FromContext(ctx)
			err = tx.QueryRow(ctx, `INSERT INTO assignment_submissions (tenant_id, assignment_id, student_id, submitted_on, content, source, submitted_at, created_by, updated_by)
				VALUES ($1, $2::uuid, $3::uuid, $4::date, $5, 'family', now(), $6::uuid, $6::uuid) RETURNING id::text`,
				t.ID, cur.ID, sid, today, text, uid).Scan(&id)
		}
		if err != nil {
			return err
		}
		if out, err = get(ctx, tx, uid, sid, cur.ID, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: action, ResourceType: "assignment_submission", ResourceID: id,
			After: map[string]any{"assignmentId": cur.ID, "studentId": sid, "source": "family", "late": out.Submission.Late}})
	})
	return out, err
}
