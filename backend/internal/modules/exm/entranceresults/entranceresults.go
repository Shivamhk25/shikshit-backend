// Package entranceresults implements EXM-04 Entrance Exam Results: the marks (or absence) of each registered candidate
// of an entrance exam (EXM-09), the rank, whether the candidate qualified, publishing, and corrections after publishing.
//
// Rules, and where each comes from:
//   - A candidate qualifies when not absent and marks are at least the passing marks. Founder answer A-40: a child must
//     pass every entrance exam of the class (ADM-05 reads that; it is not built here).
//   - Rank is competition ranking (1, 2, 2, 4): equal marks share a rank, nobody is ordered by age or roll number, and
//     absent candidates have no rank. Before publishing it is worked out when read; publishing stores it (rankSQL). CTO default, pending the founder.
//   - Results can be entered and changed until published; publishing needs a result (marks or absent) for every
//     registered candidate (CTO default, RequireCompleteToPublish). After publishing the database refuses changes except
//     through Correct, which needs a reason and keeps the old and new values (CTO default; spec: "read-only after publish").
//   - Withdrawn candidates (A-35 b, c) are not candidates: they are not listed, ranked or counted.
//
// The list shows applicants' names, so reads are audited without the search text and the API serves it to holders of the
// permission for the whole school only. The audit trail never holds a name, marks or a correction reason.
package entranceresults

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the candidate or exam does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxBatch is the most candidates one save may hold.
const MaxBatch = 200

// RequireCompleteToPublish makes publishing refuse while a registered candidate has no result. Set false to allow
// publishing with pending candidates (CTO default is true, pending the founder).
const RequireCompleteToPublish = true

// Reason length limits (characters).
const (
	MinReason = 5
	MaxReason = 500
)

// Outcomes of a candidate.
const (
	OutcomePending      = "pending"
	OutcomeAbsent       = "absent"
	OutcomeQualified    = "qualified"
	OutcomeNotQualified = "not_qualified"
)

// ConflictError means the exam is not in a state that allows this; the API answers 409 with Code.
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "entranceresults: " + e.Message }

// Result is a candidate with the result as the API shows it. Absent, Marks and Rank are nil until a result is entered
// (Absent) or when not applicable (Marks for absent candidates, Rank for absent and pending ones).
type Result struct {
	RegistrationID    string     `json:"registrationId"`
	EntranceExamID    string     `json:"entranceExamId"`
	RollNumber        int        `json:"rollNumber"`
	ApplicationNumber string     `json:"applicationNumber"`
	ApplicantName     string     `json:"applicantName"`
	ClassName         string     `json:"className"`
	Absent            *bool      `json:"absent"`
	Marks             *float64   `json:"marks"`
	Rank              *int       `json:"rank"`
	Outcome           string     `json:"outcome"`
	Qualified         bool       `json:"qualified"`
	CorrectionCount   int        `json:"correctionCount"`
	LastCorrectedAt   *time.Time `json:"lastCorrectedAt"`
}

// Filter narrows a list. EntranceExamID is required.
type Filter struct{ EntranceExamID, Outcome string }

const r = "entrance_exam_registrations"

func result(col string) string {
	return `(SELECT x.` + col + ` FROM entrance_exam_results x WHERE x.tenant_id = ` + r + `.tenant_id AND x.registration_id = ` + r + `.id)`
}

func applicant(col string) string {
	return `(SELECT ` + col + ` FROM student_registrations g WHERE g.tenant_id = ` + r + `.tenant_id AND g.id = ` + r + `.student_registration_id)`
}

var applicantName = applicant("concat_ws(' ', g.first_name, g.middle_name, g.last_name)")

// passing is the passing marks in force: the ones frozen at publishing, else the exam's.
const passing = `COALESCE((SELECT p.passing_marks FROM entrance_exam_result_publications p WHERE p.tenant_id = ` + r + `.tenant_id AND p.entrance_exam_id = ` + r + `.entrance_exam_id),
	(SELECT e.passing_marks FROM entrance_exams e WHERE e.tenant_id = ` + r + `.tenant_id AND e.id = ` + r + `.entrance_exam_id))`

var outcomeSQL = `(CASE WHEN NOT EXISTS (SELECT 1 FROM entrance_exam_results x WHERE x.tenant_id = ` + r + `.tenant_id AND x.registration_id = ` + r + `.id) THEN 'pending'
	WHEN ` + result("absent") + ` THEN 'absent' WHEN ` + result("marks") + ` >= ` + passing + ` THEN 'qualified' ELSE 'not_qualified' END)`

// rankSQL is the candidate's rank. Before publishing it is worked out now, over the registered, present candidates of the
// exam that are not withdrawn or deleted, so a withdrawal or a re-save moves it at once (competition ranking: 1, 2, 2, 4).
// After publishing it is the rank stored at that moment (and by corrections), which later withdrawals do not change.
var rankSQL = `(CASE WHEN EXISTS (SELECT 1 FROM entrance_exam_result_publications p WHERE p.tenant_id = ` + r + `.tenant_id AND p.entrance_exam_id = ` + r + `.entrance_exam_id)
	THEN ` + result("rank") + `
	WHEN ` + result("absent") + ` IS NOT FALSE THEN NULL
	ELSE (SELECT count(*) + 1 FROM entrance_exam_results y JOIN entrance_exam_registrations g2 ON g2.tenant_id = y.tenant_id AND g2.id = y.registration_id
		WHERE y.tenant_id = ` + r + `.tenant_id AND y.entrance_exam_id = ` + r + `.entrance_exam_id AND NOT y.absent
		AND y.marks > ` + result("marks") + ` AND g2.status = 'registered' AND g2.deleted_at IS NULL
		AND EXISTS (SELECT 1 FROM student_registrations a2 WHERE a2.tenant_id = g2.tenant_id AND a2.id = g2.student_registration_id AND a2.deleted_at IS NULL))::int
	END)`

func corrections(sel string) string {
	return `(SELECT ` + sel + ` FROM entrance_exam_result_corrections c JOIN entrance_exam_results x ON x.tenant_id = c.tenant_id AND x.id = c.result_id
		WHERE x.tenant_id = ` + r + `.tenant_id AND x.registration_id = ` + r + `.id)`
}

var columns = `id::text, entrance_exam_id::text, roll_number, ` + applicant("g.application_number") + `, ` + applicantName + `,
	(SELECT c.name FROM student_registrations g JOIN classes c ON c.tenant_id = g.tenant_id AND c.id = g.class_id
	  WHERE g.tenant_id = ` + r + `.tenant_id AND g.id = ` + r + `.student_registration_id),
	` + result("absent") + `, ` + result("marks::float8") + `, ` + rankSQL + `, ` + outcomeSQL + `, ` + corrections("count(*)::int") + `, ` + corrections("max(c.corrected_at)")

func scan(s resource.Scanner) (Result, error) {
	var x Result
	err := s.Scan(&x.RegistrationID, &x.EntranceExamID, &x.RollNumber, &x.ApplicationNumber, &x.ApplicantName, &x.ClassName,
		&x.Absent, &x.Marks, &x.Rank, &x.Outcome, &x.CorrectionCount, &x.LastCorrectedAt)
	x.Qualified = x.Outcome == OutcomeQualified
	return x, err
}

// SortKeys are the sort keys clients may use. Candidates without a rank or marks come last.
var SortKeys = crud.Sorts{"rollNumber": "roll_number", "applicant": "lower(" + applicantName + ")",
	"rank": "COALESCE(" + rankSQL + ", 2147483647)", "marks": "COALESCE(" + result("marks") + ", -1)", "outcome": outcomeSQL}

// DefaultSort lists in roll number order.
const DefaultSort = "rollNumber"

// candidates keeps to registered candidates of exams and applications that still exist.
var candidates = resource.Cond{SQL: `status = 'registered' AND EXISTS (SELECT 1 FROM entrance_exams e WHERE e.tenant_id = ` + r + `.tenant_id AND e.id = ` + r + `.entrance_exam_id AND e.deleted_at IS NULL)
	AND EXISTS (SELECT 1 FROM student_registrations g WHERE g.tenant_id = ` + r + `.tenant_id AND g.id = ` + r + `.student_registration_id AND g.deleted_at IS NULL)`}

var spec = resource.Spec[Result, struct{}]{
	Table: r, Action: "entrance_exam_results", ResourceType: "entrance_exam_result",
	Columns: columns, Scan: scan, ID: func(x Result) string { return x.RegistrationID },
	SearchColumns: []string{"roll_number::text", applicant("g.application_number"), applicantName},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Restrict: func(context.Context) (resource.Cond, bool) { return candidates, true },
}

// Service reads and writes entrance exam results.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Result, struct{}] {
	return resource.Store[Result, struct{}]{DB: s.DB, Spec: spec}
}

// ListAudited returns one page of an exam's candidates with their results. The read is audited with the paging and
// filters, never the search text.
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Result], error) {
	conds := []resource.Cond{{SQL: "entrance_exam_id::text = ?", Args: []any{f.EntranceExamID}}}
	if f.Outcome != "" {
		conds = append(conds, resource.Cond{SQL: outcomeSQL + " = ?", Args: []any{f.Outcome}})
	}
	return s.store().ListAudited(ctx, a, map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "",
		"entranceExamId": f.EntranceExamID, "outcome": f.Outcome}, q, conds...)
}

// View returns one candidate's result; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, registrationID string) (Result, error) {
	return s.store().View(ctx, a, registrationID)
}

// Sheet is the state of an exam's results: the figures hold no names, so reading it is not audited.
type Sheet struct {
	EntranceExamID, Code, Title string
	MaxMarks                    int
	PassingMarks                float64
	Published                   bool
	PublishedAt                 *time.Time
	Candidates, Pending, Absent int
	Qualified, NotQualified     int
}

const sheetSQL = `SELECT e.id::text, e.code, e.title, COALESCE(p.max_marks, e.max_marks), COALESCE(p.passing_marks, e.passing_marks)::float8,
	p.entrance_exam_id IS NOT NULL, p.published_at,
	count(g.id)::int,
	count(g.id) FILTER (WHERE x.id IS NULL)::int,
	count(g.id) FILTER (WHERE x.absent)::int,
	count(g.id) FILTER (WHERE x.marks >= COALESCE(p.passing_marks, e.passing_marks))::int,
	count(g.id) FILTER (WHERE x.marks < COALESCE(p.passing_marks, e.passing_marks))::int
FROM entrance_exams e
LEFT JOIN entrance_exam_result_publications p ON p.tenant_id = e.tenant_id AND p.entrance_exam_id = e.id
LEFT JOIN entrance_exam_registrations g ON g.tenant_id = e.tenant_id AND g.entrance_exam_id = e.id AND g.status = 'registered' AND g.deleted_at IS NULL
	AND EXISTS (SELECT 1 FROM student_registrations a WHERE a.tenant_id = g.tenant_id AND a.id = g.student_registration_id AND a.deleted_at IS NULL)
LEFT JOIN entrance_exam_results x ON x.tenant_id = g.tenant_id AND x.registration_id = g.id
WHERE e.id::text = $1 AND e.deleted_at IS NULL
GROUP BY e.id, p.entrance_exam_id, p.max_marks, p.passing_marks, p.published_at`

func sheetIn(ctx context.Context, tx pgx.Tx, examID string) (Sheet, error) {
	var s Sheet
	err := tx.QueryRow(ctx, sheetSQL, examID).Scan(&s.EntranceExamID, &s.Code, &s.Title, &s.MaxMarks, &s.PassingMarks, &s.Published, &s.PublishedAt,
		&s.Candidates, &s.Pending, &s.Absent, &s.Qualified, &s.NotQualified)
	if errors.Is(err, pgx.ErrNoRows) || !refs.IsUUID(examID) {
		return s, ErrNotFound
	}
	return s, err
}

// GetSheet returns the figures of one exam's results.
func (s Service) GetSheet(ctx context.Context, examID string) (Sheet, error) {
	var out Sheet
	if !refs.IsUUID(examID) {
		return out, ErrNotFound
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		out, err = sheetIn(ctx, tx, examID)
		return err
	})
	return out, err
}

// Entry is one candidate's result as entered: absent, or marks.
type Entry struct {
	RegistrationID string
	Absent         bool
	Marks          *float64
}

// checkEntry validates one entry's marks against the exam's maximum (whole or half marks, two decimals at most) and
// returns the marks rounded to two decimals.
func checkEntry(fe *crud.FieldErrors, field string, e Entry, maxMarks int) *float64 {
	switch {
	case e.Absent && e.Marks != nil:
		fe.Add(field+"marks", "marks_with_absent", "An absent candidate has no marks.")
	case !e.Absent && e.Marks == nil:
		fe.Add(field+"marks", "required", "Enter the marks, or mark the candidate absent.")
	case !e.Absent:
		v := *e.Marks
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > float64(maxMarks) {
			fe.Add(field+"marks", "out_of_range", fmt.Sprintf("Marks must be between 0 and %d, the exam's maximum.", maxMarks))
			return nil
		}
		c := v * 100
		if math.Abs(c-math.Round(c)) > 1e-6 {
			fe.Add(field+"marks", "too_precise", "Marks can have at most two decimals, for example 32.5.")
			return nil
		}
		v = math.Round(c) / 100
		return &v
	}
	return nil
}

// rerank gives every ranked candidate of the exam its rank: competition ranking by marks, highest first, over the
// registered candidates with marks. Absent and withdrawn candidates have none. Only rows that change are written.
func rerank(ctx context.Context, tx pgx.Tx, examID string) error {
	_, err := tx.Exec(ctx, `WITH ranked AS (
			SELECT x.id, rank() OVER (ORDER BY x.marks DESC) AS rk
			FROM entrance_exam_results x JOIN entrance_exam_registrations g ON g.tenant_id = x.tenant_id AND g.id = x.registration_id
			WHERE x.entrance_exam_id = $1::uuid AND NOT x.absent AND g.status = 'registered' AND g.deleted_at IS NULL)
		UPDATE entrance_exam_results x SET rank = n.rk
		FROM (SELECT x2.id, ranked.rk FROM entrance_exam_results x2 LEFT JOIN ranked ON ranked.id = x2.id WHERE x2.entrance_exam_id = $1::uuid) n
		WHERE x.id = n.id AND x.rank IS DISTINCT FROM n.rk`, examID)
	return err
}

// lockExam takes the exam's row lock, so saves, publishing and corrections of one exam take turns, and returns its
// limits: the frozen ones when published.
func lockExam(ctx context.Context, tx pgx.Tx, examID string) (maxMarks int, published bool, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(p.max_marks, e.max_marks), p.entrance_exam_id IS NOT NULL
		FROM entrance_exams e LEFT JOIN entrance_exam_result_publications p ON p.tenant_id = e.tenant_id AND p.entrance_exam_id = e.id
		WHERE e.id::text = $1 AND e.deleted_at IS NULL FOR UPDATE OF e`, examID).Scan(&maxMarks, &published)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	return maxMarks, published, err
}

// Save records results for candidates of one exam, in one transaction: all or none. A candidate's earlier result is
// replaced. Refused (409 published) once the results are published; corrections are the only change then.
func (s Service) Save(ctx context.Context, a audit.Actor, examID string, entries []Entry) (Sheet, error) {
	var fe crud.FieldErrors
	if !refs.IsUUID(examID) {
		return Sheet{}, ErrNotFound
	}
	switch {
	case len(entries) == 0:
		fe.Add("items", "required", "Enter at least one result.")
	case len(entries) > MaxBatch:
		fe.Add("items", "too_many", "Save at most 200 results at a time.")
	}
	if len(fe) > 0 {
		return Sheet{}, fe
	}
	var out Sheet
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		maxMarks, published, err := lockExam(ctx, tx, examID)
		if err != nil {
			return err
		}
		if published {
			return ConflictError{"published", "The results of this exam are published. Change one with a correction and a reason."}
		}
		var bad crud.FieldErrors
		seen := map[string]bool{}
		type row struct {
			id     string
			absent bool
			marks  *float64
		}
		var rows []row
		for i, e := range entries {
			field := "items[" + strconv.Itoa(i) + "]."
			id := strings.ToLower(strings.TrimSpace(e.RegistrationID))
			switch {
			case !refs.IsUUID(id):
				bad.Add(field+"registrationId", "invalid", "This is not a candidate id.")
				continue
			case seen[id]:
				bad.Add(field+"registrationId", "duplicate", "This candidate appears twice.")
				continue
			}
			seen[id] = true
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entrance_exam_registrations g WHERE g.id = $1::uuid AND g.entrance_exam_id = $2::uuid
				AND g.status = 'registered' AND g.deleted_at IS NULL)`, id, examID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				bad.Add(field+"registrationId", "not_a_candidate", "This is not a registered candidate of this exam.")
				continue
			}
			rows = append(rows, row{id, e.Absent, checkEntry(&bad, field, e, maxMarks)})
		}
		if len(bad) > 0 {
			return bad
		}
		t, _ := tenancy.FromContext(ctx)
		for _, w := range rows {
			if _, err := tx.Exec(ctx, `INSERT INTO entrance_exam_results (tenant_id, entrance_exam_id, registration_id, absent, marks, created_by, updated_by)
				VALUES ($1, $2::uuid, $3::uuid, $4, $5, NULLIF($6, '')::uuid, NULLIF($6, '')::uuid)
				ON CONFLICT (tenant_id, registration_id) DO UPDATE SET absent = EXCLUDED.absent, marks = EXCLUDED.marks, updated_by = EXCLUDED.updated_by`,
				t.ID, examID, w.id, w.absent, w.marks, a.UserID); err != nil {
				return err
			}
		}
		// the trail records the exam and the counts, never a name or marks
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: spec.Action + ".save", ResourceType: "entrance_exam", ResourceID: examID,
			After: map[string]any{"results": len(rows)}}); err != nil {
			return err
		}
		out, err = sheetIn(ctx, tx, examID)
		return err
	})
	return out, err
}

// Publish freezes the exam's results: the ranks are set, the exam's maximum and passing marks are kept as they are now,
// and from then on only Correct changes a result. Needs a result for every registered candidate (RequireCompleteToPublish).
func (s Service) Publish(ctx context.Context, a audit.Actor, examID string) (Sheet, error) {
	if !refs.IsUUID(examID) {
		return Sheet{}, ErrNotFound
	}
	var out Sheet
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, published, err := lockExam(ctx, tx, examID); err != nil {
			return err
		} else if published {
			return ConflictError{"already_published", "The results of this exam are already published."}
		}
		cur, err := sheetIn(ctx, tx, examID)
		if err != nil {
			return err
		}
		if cur.Candidates == 0 {
			return ConflictError{"no_candidates", "This exam has no registered candidates."}
		}
		if RequireCompleteToPublish && cur.Pending > 0 {
			return ConflictError{"results_incomplete", fmt.Sprintf("%d of %d candidates have no result yet. Enter marks or mark them absent first.", cur.Pending, cur.Candidates)}
		}
		if err := rerank(ctx, tx, examID); err != nil {
			return err
		}
		t, _ := tenancy.FromContext(ctx)
		if _, err := tx.Exec(ctx, `INSERT INTO entrance_exam_result_publications (tenant_id, entrance_exam_id, max_marks, passing_marks, published_by)
			SELECT $1, e.id, e.max_marks, e.passing_marks, NULLIF($3, '')::uuid FROM entrance_exams e WHERE e.id = $2::uuid`, t.ID, examID, a.UserID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: spec.Action + ".publish", ResourceType: "entrance_exam", ResourceID: examID,
			After: map[string]any{"candidates": cur.Candidates, "pending": cur.Pending}}); err != nil {
			return err
		}
		out, err = sheetIn(ctx, tx, examID)
		return err
	})
	return out, err
}

// Correct changes one candidate's result after publishing. The reason is required and kept with the old and new values;
// the audit trail records only that a correction was made. A candidate registered after publishing (no result yet) gets
// the result through a correction too.
func (s Service) Correct(ctx context.Context, a audit.Actor, registrationID string, e Entry, reason string) (Result, error) {
	var fe crud.FieldErrors
	if !refs.IsUUID(registrationID) {
		return Result{}, ErrNotFound
	}
	reason = strings.TrimSpace(reason)
	if n := utf8.RuneCountInString(reason); n < MinReason || n > MaxReason {
		fe.Add("reason", "invalid", fmt.Sprintf("Give the reason for the correction, %d to %d characters.", MinReason, MaxReason))
	}
	var out Result
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var examID string
		err := tx.QueryRow(ctx, `SELECT entrance_exam_id::text FROM entrance_exam_registrations WHERE id = $1::uuid AND deleted_at IS NULL AND `+candidates.SQL, registrationID).Scan(&examID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		maxMarks, published, err := lockExam(ctx, tx, examID)
		if err != nil {
			return err
		}
		if !published {
			return ConflictError{"not_published", "The results of this exam are not published. Change it with a normal save."}
		}
		marks := checkEntry(&fe, "", e, maxMarks)
		if len(fe) > 0 {
			return fe
		}
		var id string
		var oldAbsent *bool
		var oldMarks *float64
		err = tx.QueryRow(ctx, `SELECT id::text, absent, marks::float8 FROM entrance_exam_results WHERE registration_id = $1::uuid FOR UPDATE`, registrationID).Scan(&id, &oldAbsent, &oldMarks)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if id != "" && *oldAbsent == e.Absent && ((oldMarks == nil) == (marks == nil)) && (marks == nil || *oldMarks == *marks) {
			fe.Add("marks", "unchanged", "This is the result already recorded.")
			return fe
		}
		// only a correction may write a published exam's results (trigger entrance_exam_results_frozen)
		if _, err := tx.Exec(ctx, `SELECT set_config('shikshit.result_correction', 'on', true)`); err != nil {
			return err
		}
		t, _ := tenancy.FromContext(ctx)
		if err := tx.QueryRow(ctx, `INSERT INTO entrance_exam_results (tenant_id, entrance_exam_id, registration_id, absent, marks, created_by, updated_by)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, NULLIF($6, '')::uuid, NULLIF($6, '')::uuid)
			ON CONFLICT (tenant_id, registration_id) DO UPDATE SET absent = EXCLUDED.absent, marks = EXCLUDED.marks, updated_by = EXCLUDED.updated_by
			RETURNING id::text`, t.ID, examID, registrationID, e.Absent, marks, a.UserID).Scan(&id); err != nil {
			return err
		}
		if err := rerank(ctx, tx, examID); err != nil {
			return err
		}
		var corrID string
		if err := tx.QueryRow(ctx, `INSERT INTO entrance_exam_result_corrections (tenant_id, result_id, before_absent, before_marks, after_absent, after_marks, reason, corrected_by)
			VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, NULLIF($8, '')::uuid) RETURNING id::text`,
			t.ID, id, oldAbsent, oldMarks, e.Absent, marks, reason, a.UserID).Scan(&corrID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: spec.Action + ".correct", ResourceType: spec.ResourceType, ResourceID: registrationID,
			After: map[string]any{"correctionId": corrID, "entranceExamId": examID}}); err != nil {
			return err
		}
		out, err = s.store().GetIn(ctx, tx, registrationID)
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "entrance_exam_results_published_ck" {
		return Result{}, ConflictError{"published", "The results of this exam are published."}
	}
	return out, err
}
