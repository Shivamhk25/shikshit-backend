// Package leave implements STF-04 My leave: a staff member sees their balances and requests, asks for leave and
// withdraws a request still waiting. The decision is the approval engine's (FND-20, type "staff.leave"): whoever holds
// hrp.employee_leaves.edit decides, never the requester. Staff are accounts (users) until HRP staff records exist.
//
// Defaults pending founder answers A-STF04 (each has a test): calendar days count (weekends and holidays included, a half
// day counts 0.5), one calendar year per request, the first day at most MaxDaysBack days back (India), a request over
// the remaining allowance is refused (a type without an allowance is not limited), overlapping a pending or approved
// request of the same person is refused, and the HR module (hrp) must be on, as deciding is an HR permission. Own-record scope: every self method filters by the userID the API passes
// (the signed-in account); another person's request id is ErrNotFound. Every list is audited; the reason (it can be
// about health) never goes into a notification or the audit trail.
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

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// TypeKey is the approval workflow of staff leave; DecidePermission is what an approver needs (school-wide).
const (
	TypeKey          = "staff.leave"
	DecidePermission = "hrp.employee_leaves.edit"
	MaxDaysBack      = 7
	ListLimit        = 50
	ManagerLimit     = 100
)

// Statuses of a request.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusWithdrawn = "withdrawn"
)

// ErrNotFound is returned for a request or leave type the account may not use, or a malformed id.
var ErrNotFound = errors.New("leave: not found")

// ConflictError refuses a request that clashes with the state of things (409 with Code).
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "leave: " + e.Message }

// Request is a leave request.
type Request struct {
	ID, UserID, StaffName, LeaveTypeID, LeaveType string
	FirstDay, LastDay, Reason, Status             string
	HalfDay                                       bool
	Days                                          float64
	DecisionNote                                  *string
	RequestedAt                                   time.Time
	DecidedAt                                     *time.Time
}

// Balance is one leave type's position for a year.
type Balance struct {
	LeaveTypeID, Code, Name   string
	Year                      int
	AnnualDays, RemainingDays *float64
	UsedDays, PendingDays     float64
}

// Input is what a staff member sends.
type Input struct {
	LeaveTypeID, FirstDay, LastDay, Reason string
	HalfDay                                bool
}

// Service runs staff leave in the caller's institute (row-level security).
type Service struct {
	DB        tenancy.Beginner
	Approvals approvals.Service
	Now       func() time.Time // nil means time.Now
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

func parseID(v string) (string, bool) {
	u, err := uuid.Parse(strings.TrimSpace(v))
	return u.String(), err == nil
}

func trunc(v string, n int) string {
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	return string([]rune(v)[:n-1]) + "…"
}

const columns = `l.id::text, l.user_id::text, u.display_name, l.leave_type_id::text, t.name, l.first_day::text, l.last_day::text,
	l.half_day, l.days::float8, l.reason, l.status, l.decision_note, l.created_at, l.decided_at`

const from = `FROM staff_leave_requests l JOIN users u ON u.tenant_id = l.tenant_id AND u.id = l.user_id
	JOIN staff_leave_types t ON t.tenant_id = l.tenant_id AND t.id = l.leave_type_id`

func scan(r pgx.Row) (Request, error) {
	var x Request
	err := r.Scan(&x.ID, &x.UserID, &x.StaffName, &x.LeaveTypeID, &x.LeaveType, &x.FirstDay, &x.LastDay, &x.HalfDay, &x.Days,
		&x.Reason, &x.Status, &x.DecisionNote, &x.RequestedAt, &x.DecidedAt)
	return x, err
}

func collect(rows pgx.Rows) ([]Request, error) {
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		x, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ready answers ErrNotFound unless the HR module is on as well: deciding and HR's list are hrp.employee_leaves
// permissions, which an institute without HR does not have, so a request there would never be decided (question A-STF04).
func ready(ctx context.Context, tx pgx.Tx) error {
	var on bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenant_modules WHERE enabled AND module_code = 'hrp')`).Scan(&on); err != nil {
		return err
	}
	if !on {
		return ErrNotFound
	}
	return nil
}

// ensureTypes adds the default leave types (no allowances) the first time an institute uses leave.
func ensureTypes(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `INSERT INTO staff_leave_types (tenant_id, code, name)
		SELECT app_current_tenant(), v.code, v.name FROM (VALUES ('CASUAL', 'Casual leave'), ('SICK', 'Sick leave'), ('UNPAID', 'Unpaid leave')) AS v(code, name)
		WHERE NOT EXISTS (SELECT 1 FROM staff_leave_types)`)
	return err
}

// Balances returns the person's balance per active leave type for the current calendar year and records the read.
func (s Service) Balances(ctx context.Context, a audit.Actor, userID string) ([]Balance, error) {
	uid, ok := parseID(userID)
	if !ok {
		return nil, ErrNotFound
	}
	year := s.today().Year()
	out := []Balance{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := ready(ctx, tx); err != nil {
			return err
		}
		if err := ensureTypes(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT t.id::text, t.code, t.name, t.annual_days::float8,
				COALESCE(sum(l.days) FILTER (WHERE l.status = 'approved'), 0)::float8, COALESCE(sum(l.days) FILTER (WHERE l.status = 'pending'), 0)::float8
			FROM staff_leave_types t LEFT JOIN staff_leave_requests l ON l.tenant_id = t.tenant_id AND l.leave_type_id = t.id AND l.user_id = $1::uuid
				AND l.deleted_at IS NULL AND l.first_day >= make_date($2, 1, 1) AND l.first_day <= make_date($2, 12, 31)
			WHERE t.deleted_at IS NULL AND t.active GROUP BY t.id ORDER BY t.code`, uid, year)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b := Balance{Year: year}
			if err := rows.Scan(&b.LeaveTypeID, &b.Code, &b.Name, &b.AnnualDays, &b.UsedDays, &b.PendingDays); err != nil {
				return err
			}
			if b.AnnualDays != nil {
				r := *b.AnnualDays - b.UsedDays - b.PendingDays
				b.RemainingDays = &r
			}
			out = append(out, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "stf.my_leave.balances.read", ResourceType: "user", ResourceID: uid, After: map[string]any{"count": len(out)}})
	})
	return out, err
}

// List returns the person's newest requests (at most ListLimit) and records the read.
func (s Service) List(ctx context.Context, a audit.Actor, userID string) ([]Request, error) {
	uid, ok := parseID(userID)
	if !ok {
		return nil, ErrNotFound
	}
	var out []Request
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := ready(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` `+from+` WHERE l.user_id = $1::uuid AND l.deleted_at IS NULL ORDER BY l.created_at DESC, l.id DESC LIMIT $2`, uid, ListLimit)
		if err != nil {
			return err
		}
		if out, err = collect(rows); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "stf.my_leave.read", ResourceType: "user", ResourceID: uid, After: map[string]any{"count": len(out)}})
	})
	return out, err
}

// ListAll is the HR and Admin view of every staff member's requests, optionally of one status or one person. The
// caller's permission (hrp.employee_leaves.view) is checked by the API; the read is audited.
func (s Service) ListAll(ctx context.Context, a audit.Actor, status, userID string) ([]Request, error) {
	var uid *string
	if strings.TrimSpace(userID) != "" {
		v, ok := parseID(userID)
		if !ok {
			return nil, ErrNotFound
		}
		uid = &v
	}
	var out []Request
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+` `+from+` WHERE l.deleted_at IS NULL AND ($1 = '' OR l.status = $1) AND ($2::uuid IS NULL OR l.user_id = $2::uuid)
			ORDER BY l.created_at DESC, l.id DESC LIMIT $3`, status, uid, ManagerLimit)
		if err != nil {
			return err
		}
		if out, err = collect(rows); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "stf.leave_requests.read", ResourceType: "staff_leave_request", After: map[string]any{"count": len(out), "status": status}})
	})
	return out, err
}

// Normalise trims and validates a request against today (India) and returns the days it counts.
func Normalise(in Input, today time.Time) (Input, float64, error) {
	in.Reason, in.FirstDay, in.LastDay = strings.TrimSpace(in.Reason), strings.TrimSpace(in.FirstDay), strings.TrimSpace(in.LastDay)
	var fe crud.FieldErrors
	fe.Required("reason", "reason", in.Reason, 500)
	first, ferr := time.Parse("2006-01-02", in.FirstDay)
	if ferr != nil {
		fe.Add("firstDay", "invalid_date", "Enter the first day as YYYY-MM-DD.")
	}
	last, lerr := time.Parse("2006-01-02", in.LastDay)
	if lerr != nil {
		fe.Add("lastDay", "invalid_date", "Enter the last day as YYYY-MM-DD.")
	}
	days := 0.0
	if ferr == nil && lerr == nil {
		switch {
		case last.Before(first):
			fe.Add("lastDay", "before_first_day", "The last day cannot be before the first day.")
		case first.Year() != last.Year():
			fe.Add("lastDay", "crosses_year", "File one request per calendar year.")
		case in.HalfDay && !first.Equal(last):
			fe.Add("halfDay", "half_day_one_day", "A half day is a single day.")
		default:
			days = last.Sub(first).Hours()/24 + 1
			if in.HalfDay {
				days = 0.5
			}
		}
	}
	if ferr == nil && first.Before(today.AddDate(0, 0, -MaxDaysBack)) {
		fe.Add("firstDay", "too_far_back", fmt.Sprintf("Leave can be asked for at most %d days back.", MaxDaysBack))
	}
	return in, days, fe.OrNil()
}

// Create files a request for the person: the request and its approval, in one transaction.
func (s Service) Create(ctx context.Context, a audit.Actor, userID string, in Input) (Request, error) {
	in, days, err := Normalise(in, s.today())
	if err != nil {
		return Request{}, err
	}
	uid, ok := parseID(userID)
	if !ok {
		return Request{}, ErrNotFound
	}
	tid, ok := parseID(in.LeaveTypeID)
	if !ok {
		return Request{}, ErrNotFound
	}
	tn, ok := tenancy.FromContext(ctx)
	if !ok {
		return Request{}, tenancy.ErrNoTenant
	}
	var out Request
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := ready(ctx, tx); err != nil {
			return err
		}
		if err := ensureTypes(ctx, tx); err != nil {
			return err
		}
		var allowance *float64
		if err := tx.QueryRow(ctx, `SELECT annual_days::float8 FROM staff_leave_types WHERE id = $1::uuid AND deleted_at IS NULL AND active`, tid).Scan(&allowance); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		// one person's requests take turns, so two overlapping ones sent at once cannot both pass the checks
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "stf.leave|"+tn.ID+"|"+uid); err != nil {
			return err
		}
		var clash bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff_leave_requests WHERE user_id = $1::uuid AND deleted_at IS NULL AND status IN ('pending', 'approved')
			AND first_day <= $3::date AND last_day >= $2::date)`, uid, in.FirstDay, in.LastDay).Scan(&clash); err != nil {
			return err
		}
		if clash {
			return ConflictError{"overlaps", "These days overlap leave you already asked for."}
		}
		if allowance != nil {
			var taken float64
			if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(days), 0)::float8 FROM staff_leave_requests WHERE user_id = $1::uuid AND leave_type_id = $2::uuid AND deleted_at IS NULL
				AND status IN ('pending', 'approved') AND extract(year FROM first_day) = extract(year FROM $3::date)`, uid, tid, in.FirstDay).Scan(&taken); err != nil {
				return err
			}
			if taken+days > *allowance {
				return ConflictError{"insufficient_balance", fmt.Sprintf("Only %.1f days remain for this leave type.", max(*allowance-taken, 0))}
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO staff_leave_requests (tenant_id, user_id, leave_type_id, first_day, last_day, half_day, days, reason)
			VALUES ($1, $2::uuid, $3::uuid, $4::date, $5::date, $6, $7, $8) RETURNING id::text`, tn.ID, uid, tid, in.FirstDay, in.LastDay, in.HalfDay, days, in.Reason).Scan(&id); err != nil {
			return err
		}
		x, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` `+from+` WHERE l.id = $1::uuid`, id))
		if err != nil {
			return err
		}
		// the summary goes into approvers' notifications: who, which type and days, never the reason
		req, err := s.Approvals.Submit(ctx, tx, a, approvals.SubmitInput{TypeKey: TypeKey, SubjectID: id,
			Summary: trunc(x.StaffName+", "+x.LeaveType+", "+span(x.FirstDay, x.LastDay), 300)})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE staff_leave_requests SET approval_request_id = $2::uuid WHERE id = $1::uuid`, id, req.ID); err != nil {
			return err
		}
		out = x
		return audit.Record(ctx, tx, a, audit.Entry{Action: "stf.my_leave.create", ResourceType: "staff_leave_request", ResourceID: id,
			After: map[string]any{"leaveTypeId": tid, "firstDay": in.FirstDay, "lastDay": in.LastDay, "days": days, "approvalRequestId": req.ID}})
	})
	return out, err
}

func span(first, last string) string {
	if first == last {
		return first
	}
	return first + " to " + last
}

// Withdraw ends the person's own pending request through its approval request (which runs the OnCancelled hook).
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
		if err := ready(ctx, tx); err != nil {
			return err
		}
		var status string
		err := tx.QueryRow(ctx, `SELECT status, approval_request_id::text FROM staff_leave_requests WHERE id = $1::uuid AND user_id = $2::uuid AND deleted_at IS NULL`, lid, uid).Scan(&status, &reqID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != StatusPending || reqID == nil {
			return ConflictError{"not_pending", "This request was " + status + " and can no longer be withdrawn."}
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
		out, err = scan(tx.QueryRow(ctx, `SELECT `+columns+` `+from+` WHERE l.id = $1::uuid`, lid))
		return err
	})
	return out, err
}

// Register adds the "staff.leave" workflow type. Approved, rejected and withdrawn move the request in the deciding
// transaction; balances are read from approved requests, so approval updates them.
func Register(reg *approvals.Registry) error {
	return reg.Register(approvals.Type{Key: TypeKey, Title: "Staff leave request",
		Steps:      []approvals.Step{{Name: "Approval", Permission: DecidePermission}},
		OnApproved: settle(StatusApproved), OnRejected: settle(StatusRejected), OnCancelled: settle(StatusWithdrawn)})
}

func settle(status string) approvals.Hook {
	return func(ctx context.Context, tx pgx.Tx, actor audit.Actor, r approvals.Request) error {
		tag, err := tx.Exec(ctx, `UPDATE staff_leave_requests SET status = $2, decided_at = now(), decided_by = $3::uuid,
				decision_note = (SELECT NULLIF(btrim(e.comment), '') FROM approval_events e WHERE e.request_id = $4::uuid AND e.action IN ('approved', 'rejected') ORDER BY e.created_at DESC LIMIT 1)
			WHERE id::text = $1 AND status = 'pending' AND deleted_at IS NULL`, r.SubjectID, status, actor.UserID, r.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: "stf.leave_requests." + status, ResourceType: "staff_leave_request", ResourceID: r.SubjectID,
			Before: map[string]any{"status": StatusPending}, After: map[string]any{"status": status, "approvalRequestId": r.ID}})
	}
}
