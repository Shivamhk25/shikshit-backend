// Package leave implements SLF-08 leave and absence requests: a parent asks the school to excuse a child for some
// days (a student account may ask for itself), sees how each request went, and may withdraw one still waiting.
//
// A request writes three rows in one transaction: a student absence report (ATT-04: stage "reported", excuse
// requested, reported by the requester's name), an approval request of type "student.leave" scoped to the child's
// class section, and the student_leave_requests row that links them. The approval hooks move the report: approved ⇒
// "excused", rejected ⇒ "not_excused", withdrawn ⇒ the report is removed (soft). Attendance marks are never changed
// (founder A-38).
//
// Rules enforced here (each has a test):
//   - only a child stuscope.SelfOrChildOfAccount allows, while the Students and Attendance modules are on; any other
//     student, or a malformed id, is ErrNotFound;
//   - the first day away is at most MaxDaysBack days before today in India (founder A-38), any future day is fine;
//   - a request may not overlap a pending or approved request of the same child (409 overlaps);
//   - only the person who asked may withdraw, and only while it is pending (409 not_pending);
//   - who decides is the approval engine's rule: att.student_absences.edit covering the child's class section, never
//     the requester;
//   - every list is audited; the reason (it can be about health) never goes into a notification or the audit trail.
package leave

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// TypeKey is the approval workflow of leave requests.
const TypeKey = "student.leave"

// DecidePermission is what an approver needs, on the child's class section or school-wide (founder A-38).
const DecidePermission = "att.student_absences.edit"

// MaxDaysBack is how many calendar days before today (India) a request may start (founder A-38).
const MaxDaysBack = 7

// ListLimit is the most requests one list returns.
const ListLimit = 50

// Statuses of a request.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusWithdrawn = "withdrawn"
)

// ErrNotFound is returned for a request or child the account may not see, a malformed id, or a module that is off.
var ErrNotFound = errors.New("leave: not found")

// ConflictError refuses a request that clashes with the state of things (409 with Code).
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "leave: " + e.Message }

// ForbiddenError refuses an action the caller may not take on a request they can see (403).
type ForbiddenError struct{ Message string }

func (e ForbiddenError) Error() string { return "leave: " + e.Message }

// Request is a leave request as the family sees it. Code is the number of its absence report (ABS-000123), the
// number the school sees too.
type Request struct {
	ID, Code, StudentID, StudentName string
	FirstDayAway, LastDayAway        string
	Reason, Status                   string
	DecisionNote                     *string
	RequestedAt                      time.Time
	DecidedAt                        *time.Time
}

// Input is what a family sends.
type Input struct{ StudentID, FirstDayAway, LastDayAway, Reason string }

// Service runs leave requests. Every method runs in the caller's institute (row-level security). Approvals must hold
// a registry on which Register was called.
type Service struct {
	DB        tenancy.Beginner
	Approvals approvals.Service
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

var ist = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

func (s Service) today() time.Time {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	y, m, d := now().In(ist).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// modules the requests need: the child is a student, the request is an absence report
var modules = []string{"stu", "att"}

// child reports whether the account may see the student in self-service while every needed module is on.
func child(ctx context.Context, tx pgx.Tx, userID, studentID string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students s WHERE s.id = $2::uuid AND s.deleted_at IS NULL
		AND (SELECT count(DISTINCT tm.module_code) FROM tenant_modules tm WHERE tm.enabled AND tm.module_code = ANY($3::text[])) = cardinality($3::text[])
		AND `+stuscope.SelfOrChildOfAccount("s.id", "$1")+`)`, userID, studentID, modules).Scan(&ok)
	return ok, err
}

func parseID(v string) (string, bool) {
	u, err := uuid.Parse(strings.TrimSpace(v))
	if err != nil {
		return "", false
	}
	return u.String(), true
}

const columns = `l.id::text, ar.code, l.student_id::text, btrim(s.first_name || ' ' || COALESCE(s.last_name, '')),
	l.first_day_away::text, l.last_day_away::text, l.reason, l.status, l.decision_note, l.created_at, l.decided_at`

const from = `FROM student_leave_requests l
	JOIN student_absence_reports ar ON ar.tenant_id = l.tenant_id AND ar.id = l.absence_report_id
	JOIN students s ON s.tenant_id = l.tenant_id AND s.id = l.student_id`

func scan(r pgx.Row) (Request, error) {
	var x Request
	err := r.Scan(&x.ID, &x.Code, &x.StudentID, &x.StudentName, &x.FirstDayAway, &x.LastDayAway, &x.Reason, &x.Status,
		&x.DecisionNote, &x.RequestedAt, &x.DecidedAt)
	return x, err
}

func get(ctx context.Context, tx pgx.Tx, id string) (Request, error) {
	x, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` `+from+` WHERE l.id = $1::uuid AND l.deleted_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// List returns the newest requests (at most ListLimit) of one child, or of every child the account may see when
// studentID is empty, and records the read.
func (s Service) List(ctx context.Context, a audit.Actor, userID, studentID string) ([]Request, error) {
	uid, ok := parseID(userID)
	if !ok {
		return nil, ErrNotFound
	}
	var sid *string
	if strings.TrimSpace(studentID) != "" {
		v, ok := parseID(studentID)
		if !ok {
			return nil, ErrNotFound
		}
		sid = &v
	}
	out := []Request{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if sid != nil {
			ok, err := child(ctx, tx, uid, *sid)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNotFound
			}
		} else {
			var on bool
			if err := tx.QueryRow(ctx, `SELECT count(DISTINCT module_code) = cardinality($1::text[]) FROM tenant_modules WHERE enabled AND module_code = ANY($1::text[])`,
				modules).Scan(&on); err != nil {
				return err
			}
			if !on {
				return ErrNotFound
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` `+from+`
			WHERE l.deleted_at IS NULL AND s.deleted_at IS NULL AND ($2::uuid IS NULL OR l.student_id = $2::uuid)
			AND `+stuscope.SelfOrChildOfAccount("l.student_id", "$1")+`
			ORDER BY l.created_at DESC, l.id DESC LIMIT $3`, uid, sid, ListLimit)
		if err != nil {
			return err
		}
		for rows.Next() {
			x, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		e := audit.Entry{Action: "slf.leave_requests.read", ResourceType: "student_leave_request", After: map[string]any{"count": len(out)}}
		if sid != nil {
			e.ResourceType, e.ResourceID = "student", *sid
		}
		return audit.Record(ctx, tx, a, e)
	})
	return out, err
}

// Normalise trims and validates a request against today (India). The rule codes are too_far_back (first day more
// than MaxDaysBack days ago) and before_first_day (last day before the first).
func Normalise(in Input, today time.Time) (Input, error) {
	in.StudentID, in.Reason = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.Reason)
	in.FirstDayAway, in.LastDayAway = strings.TrimSpace(in.FirstDayAway), strings.TrimSpace(in.LastDayAway)
	var fe crud.FieldErrors
	fe.Required("reason", "reason", in.Reason, 500)
	first, ferr := time.Parse("2006-01-02", in.FirstDayAway)
	if ferr != nil {
		fe.Add("firstDayAway", "invalid_date", "Enter the first day away as YYYY-MM-DD.")
	}
	last, lerr := time.Parse("2006-01-02", in.LastDayAway)
	if lerr != nil {
		fe.Add("lastDayAway", "invalid_date", "Enter the last day away as YYYY-MM-DD.")
	}
	if ferr == nil && first.Before(today.AddDate(0, 0, -MaxDaysBack)) {
		fe.Add("firstDayAway", "too_far_back", fmt.Sprintf("Leave can be asked for at most %d days back.", MaxDaysBack))
	}
	if ferr == nil && lerr == nil && last.Before(first) {
		fe.Add("lastDayAway", "before_first_day", "The last day away cannot be before the first day.")
	}
	return in, fe.OrNil()
}

func trunc(v string, n int) string {
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	return string([]rune(v)[:n-1]) + "…"
}

// Create files a request for one of the account's children: the absence report, the request and its approval, in
// one transaction.
func (s Service) Create(ctx context.Context, a audit.Actor, userID string, in Input) (Request, error) {
	in, err := Normalise(in, s.today())
	if err != nil {
		return Request{}, err
	}
	uid, ok := parseID(userID)
	if !ok {
		return Request{}, ErrNotFound
	}
	sid, ok := parseID(in.StudentID)
	if !ok {
		return Request{}, ErrNotFound
	}
	tn, ok := tenancy.FromContext(ctx)
	if !ok {
		return Request{}, tenancy.ErrNoTenant
	}
	var out Request
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := child(ctx, tx, uid, sid)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		// requests of one child take turns, so two overlapping ones sent at once cannot both pass the check
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "slf.leave|"+tn.ID+"|"+sid); err != nil {
			return err
		}
		var clash *string
		err = tx.QueryRow(ctx, `SELECT ar.code `+from+` WHERE l.student_id = $1::uuid AND l.deleted_at IS NULL AND l.status IN ('pending', 'approved')
			AND l.first_day_away <= $3::date AND l.last_day_away >= $2::date ORDER BY l.first_day_away LIMIT 1`, sid, in.FirstDayAway, in.LastDayAway).Scan(&clash)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			return ConflictError{"overlaps", "These days overlap leave already asked for (" + *clash + ")."}
		}
		var requester string
		if err := tx.QueryRow(ctx, `SELECT display_name FROM users WHERE id = $1::uuid`, uid).Scan(&requester); err != nil {
			return err
		}
		var reportID, code, id string
		if err := tx.QueryRow(ctx, `INSERT INTO student_absence_reports (tenant_id, student_id, reason, first_day_away, last_day_away, excuse_requested, stage, reported_by, created_by, updated_by)
			VALUES ($1, $2::uuid, $3, $4::date, $5::date, true, 'reported', $6, $7::uuid, $7::uuid) RETURNING id::text, code`,
			tn.ID, sid, in.Reason, in.FirstDayAway, in.LastDayAway, trunc(requester, 100), uid).Scan(&reportID, &code); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO student_leave_requests (tenant_id, student_id, absence_report_id, first_day_away, last_day_away, reason, requested_by)
			VALUES ($1, $2::uuid, $3::uuid, $4::date, $5::date, $6, $7::uuid) RETURNING id::text`,
			tn.ID, sid, reportID, in.FirstDayAway, in.LastDayAway, in.Reason, uid).Scan(&id); err != nil {
			return err
		}
		x, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		// the summary goes into approvers' notifications: who and which days, never the reason
		req, err := s.Approvals.Submit(ctx, tx, a, approvals.SubmitInput{TypeKey: TypeKey, SubjectID: id,
			Summary: trunc(x.StudentName+", "+span(x.FirstDayAway, x.LastDayAway)+" ("+code+")", 300)})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE student_leave_requests SET approval_request_id = $2::uuid WHERE id = $1::uuid`, id, req.ID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "student_absences.create", ResourceType: "student_absence", ResourceID: reportID,
			After: map[string]any{"studentId": sid, "firstDayAway": in.FirstDayAway, "lastDayAway": in.LastDayAway, "leaveRequestId": id}}); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "slf.leave_requests.create", ResourceType: "student_leave_request", ResourceID: id,
			After: map[string]any{"studentId": sid, "firstDayAway": in.FirstDayAway, "lastDayAway": in.LastDayAway,
				"absenceReportId": reportID, "approvalRequestId": req.ID}}); err != nil {
			return err
		}
		out = x
		return nil
	})
	return out, err
}

// span writes "2026-12-03" or "2026-12-03 to 2026-12-05".
func span(first, last string) string {
	if first == last {
		return first
	}
	return first + " to " + last
}

// Withdraw ends a pending request through its approval request (which runs the OnCancelled hook): the request is
// "withdrawn" and its absence report removed. Only the person who asked may do it.
func (s Service) Withdraw(ctx context.Context, a audit.Actor, access authz.Access, userID, id string) (Request, error) {
	uid, ok := parseID(userID)
	if !ok {
		return Request{}, ErrNotFound
	}
	lid, ok := parseID(id)
	if !ok {
		return Request{}, ErrNotFound
	}
	var reqID *string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var studentID, status, requestedBy string
		err := tx.QueryRow(ctx, `SELECT student_id::text, status, requested_by::text, approval_request_id::text FROM student_leave_requests
			WHERE id = $1::uuid AND deleted_at IS NULL`, lid).Scan(&studentID, &status, &requestedBy, &reqID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ok, err := child(ctx, tx, uid, studentID); err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		switch {
		case status != StatusPending:
			return ConflictError{"not_pending", "This request was " + status + " and can no longer be withdrawn."}
		case requestedBy != uid:
			return ForbiddenError{"Only the person who asked for this leave can withdraw it."}
		case reqID == nil:
			return ConflictError{"not_pending", "This request has no approval to withdraw."}
		}
		return nil
	})
	if err != nil {
		return Request{}, err
	}
	if _, err := s.Approvals.Cancel(ctx, a, access, *reqID, ""); err != nil {
		var ce approvals.ConflictError
		if errors.As(err, &ce) {
			return Request{}, ConflictError{"not_pending", "This request was decided meanwhile and can no longer be withdrawn."}
		}
		return Request{}, err
	}
	var out Request
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = get(ctx, tx, lid)
		return err
	})
	return out, err
}
