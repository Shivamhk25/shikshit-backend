// Package feedeclarations implements FEE-06 Payment Declarations: a parent says they paid a fee outside the counter
// (bank transfer, UPI, cheque) with the reference; fee staff accept it, which a second person approves before a normal
// receipt is posted for the declared amount and day, or reject it with a reason. The parent is told either way.
package feedeclarations

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned for a declaration (or child) the caller may not see.
var ErrNotFound = resource.ErrNotFound

// Methods are the ways a parent can say they paid.
var Methods = []string{"bank_transfer", "upi", "cheque"}

// Input is what a parent declares.
type Input struct {
	StudentID, ScheduleID, PaidOn, Method, Reference string
	Amount                                           int
	Note                                             *string
}

// Declaration is a declaration as the API shows it.
type Declaration struct {
	ID, AckNo, StudentID, StudentName, RegistrationCode, ScheduleID, ScheduleName string
	PaidOn, Method, Reference, Status                                             string
	Note, DeclaredBy, SentBy, DecidedBy, DecisionNote, ReceiptID, ReceiptNumber   *string
	Proposed, ProposedReason                                                      *string
	DecidedAt                                                                     *time.Time
	Amount                                                                        int
	CreatedAt                                                                     time.Time
}

// Filter narrows the staff list.
type Filter struct{ Status, StudentID, ScheduleID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"createdAt": "d.created_at", "paidOn": "d.paid_on", "amount": "d.amount", "studentName": "student_name"}

// DefaultSort lists the oldest first, so the longest-waiting are reviewed first.
const DefaultSort = "createdAt"

// DueSchedule is one fee schedule a parent can pay, with what is owed today.
type DueSchedule struct {
	ScheduleID, ScheduleName, DueDate, YearName string
	TotalDue                                    int
}

// Service reads and writes declarations. Approvals files the request when staff accept one; the receipt is posted
// when it is approved (Register).
type Service struct {
	DB        tenancy.Beginner
	Fees      feecollection.Service
	Approvals approvals.Service
}

const columns = `d.id::text, d.ack_no, d.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) AS student_name, st.registration_code,
	d.schedule_id::text, fs.name, d.paid_on::text, d.method, d.reference, d.status, d.note,
	(SELECT u.display_name FROM users u WHERE u.tenant_id = d.tenant_id AND u.id = d.declared_by),
	(SELECT u.display_name FROM users u WHERE u.tenant_id = d.tenant_id AND u.id = d.sent_by),
	(SELECT u.display_name FROM users u WHERE u.tenant_id = d.tenant_id AND u.id = d.decided_by),
	d.decision_note, d.receipt_id::text, (SELECT r.receipt_no FROM fee_receipts r WHERE r.tenant_id = d.tenant_id AND r.id = d.receipt_id),
	d.decided_at, d.amount, d.created_at, d.proposed, d.proposed_reason`

const from = ` FROM fee_payment_declarations d
	JOIN students st ON st.tenant_id = d.tenant_id AND st.id = d.student_id
	JOIN fee_schedules fs ON fs.tenant_id = d.tenant_id AND fs.id = d.schedule_id`

func scan(row pgx.Row) (Declaration, error) {
	var x Declaration
	err := row.Scan(&x.ID, &x.AckNo, &x.StudentID, &x.StudentName, &x.RegistrationCode, &x.ScheduleID, &x.ScheduleName, &x.PaidOn, &x.Method, &x.Reference, &x.Status, &x.Note,
		&x.DeclaredBy, &x.SentBy, &x.DecidedBy, &x.DecisionNote, &x.ReceiptID, &x.ReceiptNumber, &x.DecidedAt, &x.Amount, &x.CreatedAt, &x.Proposed, &x.ProposedReason)
	return x, err
}

func (s Service) get(ctx context.Context, tx pgx.Tx, id string) (Declaration, error) {
	x, err := scan(tx.QueryRow(ctx, `SELECT `+columns+from+` WHERE d.id::text = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// ---- parent side

func isChild(ctx context.Context, tx pgx.Tx, userID, studentID string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students s WHERE s.id::text = $2 AND s.deleted_at IS NULL AND `+stuscope.ChildOfAccount("s.id", "$1")+`)`, userID, studentID).Scan(&ok)
	return ok, err
}

// MyDues lists, for one of the signed-in parent's children, the active fee schedules of the years the child is
// enrolled in, with what is owed today (late fees included, as at the counter).
func (s Service) MyDues(ctx context.Context, userID, studentID string) ([]DueSchedule, error) {
	out := []DueSchedule{}
	var list []DueSchedule
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := isChild(ctx, tx, userID, studentID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		rows, err := tx.Query(ctx, `SELECT fs.id::text, fs.name, fs.due_date::text, y.name FROM fee_schedules fs
			JOIN academic_years y ON y.tenant_id = fs.tenant_id AND y.id = fs.year_id
			WHERE fs.status = 'active' AND fs.deleted_at IS NULL
			AND EXISTS (SELECT 1 FROM student_enrollments e WHERE e.tenant_id = fs.tenant_id AND e.student_id::text = $1 AND e.year_id = fs.year_id AND e.status = 'enrolled' AND e.deleted_at IS NULL)
			ORDER BY fs.due_date, fs.name`, studentID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DueSchedule
			if err := rows.Scan(&d.ScheduleID, &d.ScheduleName, &d.DueDate, &d.YearName); err != nil {
				return err
			}
			list = append(list, d)
		}
		return rows.Err()
	})
	if err != nil {
		return out, err
	}
	for _, d := range list {
		dues, err := s.Fees.Dues(ctx, d.ScheduleID, studentID, "")
		if err != nil {
			return out, err
		}
		d.TotalDue = dues.TotalDue
		out = append(out, d)
	}
	return out, nil
}

func normalise(in Input, today string) (Input, error) {
	var errs crud.FieldErrors
	in.StudentID, in.ScheduleID, in.PaidOn, in.Method, in.Reference = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.ScheduleID), strings.TrimSpace(in.PaidOn), strings.TrimSpace(in.Method), strings.TrimSpace(in.Reference)
	in.Note = crud.TrimPtr(in.Note)
	if _, err := time.Parse("2006-01-02", in.PaidOn); err != nil {
		errs.Add("paidOn", "invalid_date", "Enter the day you paid as YYYY-MM-DD.")
	} else if in.PaidOn > today {
		errs.Add("paidOn", "in_future", "The payment day cannot be in the future.")
	}
	errs.Choice("method", in.Method, Methods...)
	errs.Required("reference", "the transaction or cheque reference", in.Reference, 100)
	errs.Optional("note", "note", in.Note, 500)
	if in.Amount <= 0 || in.Amount > 1_000_000_000 {
		errs.Add("amount", "out_of_range", "Enter the amount you paid.")
	}
	return in, errs.OrNil()
}

// Declare records a parent's declaration for one of their children. It must not be more than is owed today.
func (s Service) Declare(ctx context.Context, a audit.Actor, userID string, in Input) (Declaration, error) {
	in, err := normalise(in, feecollection.Today(time.Now()))
	if err != nil {
		return Declaration{}, err
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := isChild(ctx, tx, userID, in.StudentID)
		if err != nil {
			return err
		}
		if !ok {
			return crud.FieldErrors{{Field: "studentId", Code: "not_found", Message: "This child is not linked to your account."}}
		}
		return nil
	})
	if err != nil {
		return Declaration{}, err
	}
	dues, err := s.Fees.Dues(ctx, in.ScheduleID, in.StudentID, "")
	if err != nil {
		return Declaration{}, err
	}
	if dues.TotalDue == 0 {
		return Declaration{}, crud.FieldErrors{{Field: "scheduleId", Code: "nothing_due", Message: "Nothing is owed for this fee schedule."}}
	}
	if in.Amount > dues.TotalDue {
		return Declaration{}, crud.FieldErrors{{Field: "amount", Code: "more_than_due", Message: "This is more than is owed (" + rupees(dues.TotalDue) + ")."}}
	}
	var id string
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if err := tx.QueryRow(ctx, `INSERT INTO fee_payment_declarations (tenant_id, ack_no, student_id, schedule_id, amount, paid_on, method, reference, note, declared_by)
			VALUES ($1, '', $2::uuid, $3::uuid, $4, $5::date, $6, $7, $8, $9::uuid) RETURNING id::text`,
			tn.ID, in.StudentID, in.ScheduleID, in.Amount, in.PaidOn, in.Method, in.Reference, in.Note, userID).Scan(&id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "payment_declarations.create", ResourceType: "payment_declaration", ResourceID: id,
			After: map[string]any{"studentId": in.StudentID, "scheduleId": in.ScheduleID, "amount": in.Amount, "method": in.Method, "paidOn": in.PaidOn}})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "fee_payment_declarations_one_waiting_uq" {
		return Declaration{}, crud.FieldErrors{{Field: "scheduleId", Code: "already_waiting", Message: "A declaration for this fee schedule is already waiting for the school to check it."}}
	}
	if err != nil {
		return Declaration{}, err
	}
	var x Declaration
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		x, err = s.get(ctx, tx, id)
		return err
	})
	return x, err
}

// Mine lists the declarations for the signed-in parent's children, newest first.
func (s Service) Mine(ctx context.Context, userID string) ([]Declaration, error) {
	out := []Declaration{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+from+` WHERE `+stuscope.ChildOfAccount("d.student_id", "$1")+` ORDER BY d.created_at DESC, d.id LIMIT 200`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scan(rows)
			if err != nil {
				return err
			}
			if x.Status == "awaiting_approval" {
				x.Status = "awaiting_review" // the school's second check is not the parent's concern
			}
			x.SentBy, x.Proposed, x.ProposedReason = nil, nil, nil
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// ---- staff side

// List returns one page of declarations, oldest first by default. Tenant-wide grants only.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Declaration], error) {
	out := crud.Page[Declaration]{Items: []Declaration{}, Page: q.Page, Size: q.Size}
	if _, limited := scope.ClassSections(ctx); limited {
		return out, nil
	}
	if f.Status != "" {
		var errs crud.FieldErrors
		errs.Choice("status", f.Status, "awaiting_review", "awaiting_approval", "accepted", "rejected")
		if err := errs.OrNil(); err != nil {
			return out, err
		}
	}
	var where []string
	var args []any
	for _, c := range []struct{ cond, v string }{{"d.status = ?", f.Status}, {"d.student_id::text = ?", f.StudentID}, {"d.schedule_id::text = ?", f.ScheduleID}} {
		if c.v != "" {
			args = append(args, c.v)
			where = append(where, strings.ReplaceAll(c.cond, "?", "$"+strconv.Itoa(len(args))))
		}
	}
	if q.Search != "" {
		args = append(args, crud.LikePattern(q.Search))
		n := "$" + strconv.Itoa(len(args))
		where = append(where, `(d.ack_no ILIKE `+n+` ESCAPE '\' OR d.reference ILIKE `+n+` ESCAPE '\' OR st.registration_code ILIKE `+n+` ESCAPE '\' OR (st.first_name || ' ' || COALESCE(st.last_name, '')) ILIKE `+n+` ESCAPE '\')`)
	}
	cond := "TRUE"
	if len(where) > 0 {
		cond = strings.Join(where, " AND ")
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*)`+from+` WHERE `+cond, args...).Scan(&out.Total); err != nil {
			return err
		}
		order := q.OrderBy
		if order == "" {
			order = "d.created_at"
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+from+` WHERE `+cond+` ORDER BY `+order+`, d.id LIMIT `+strconv.Itoa(q.Size)+` OFFSET `+strconv.Itoa(q.Offset()), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scan(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, x)
		}
		return rows.Err()
	})
	return out, err
}

// Get returns one declaration. Tenant-wide grants only.
func (s Service) Get(ctx context.Context, id string) (Declaration, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Declaration{}, ErrNotFound
	}
	var x Declaration
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		x, err = s.get(ctx, tx, id)
		return err
	})
	return x, err
}

func waiting(x Declaration) error {
	if x.Status != "awaiting_review" {
		return crud.FieldErrors{{Field: "status", Code: "decided", Message: "This declaration was already " + strings.ReplaceAll(x.Status, "_", " ") + "."}}
	}
	return nil
}

// Accept proposes accepting a declaration and sends it for approval by a second person (founder: another
// Accountant; the engine never lets the sender decide). The approver's yes posts the receipt (see Register); a no sends
// it back to awaiting_review.
func (s Service) Accept(ctx context.Context, a audit.Actor, id string) (Declaration, error) {
	return s.propose(ctx, a, id, "accept", "")
}

// Reject proposes rejecting a declaration with the reason the parent will read, and sends it for approval the same way.
// The approver's yes rejects it and tells the parent.
func (s Service) Reject(ctx context.Context, a audit.Actor, id, reason string) (Declaration, error) {
	reason = strings.TrimSpace(reason)
	var errs crud.FieldErrors
	errs.Required("reason", "the reason", reason, 500)
	if err := errs.OrNil(); err != nil {
		return Declaration{}, err
	}
	return s.propose(ctx, a, id, "reject", reason)
}

func (s Service) propose(ctx context.Context, a audit.Actor, id, decision, reason string) (Declaration, error) {
	x, err := s.Get(ctx, id)
	if err != nil {
		return x, err
	}
	if err := waiting(x); err != nil {
		return x, err
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM fee_payment_declarations WHERE id::text = $1 FOR UPDATE`, id).Scan(&status); err != nil {
			return err
		}
		if err := waiting(Declaration{Status: status}); err != nil {
			return err
		}
		var why *string
		if reason != "" {
			why = &reason
		}
		if _, err := tx.Exec(ctx, `UPDATE fee_payment_declarations SET status = 'awaiting_approval', proposed = $3, proposed_reason = $4, sent_by = $2::uuid, sent_at = now() WHERE id::text = $1`,
			id, a.UserID, decision, why); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "payment_declarations.send_for_approval", ResourceType: "payment_declaration", ResourceID: id,
			Before: map[string]any{"status": "awaiting_review"}, After: map[string]any{"status": "awaiting_approval", "proposed": decision, "reason": reason}}); err != nil {
			return err
		}
		rs := float64(x.Amount) / 100
		what := "Accept "
		if decision == "reject" {
			what = "Reject "
		}
		summary := what + x.AckNo + ": " + rupees(x.Amount) + " for " + x.StudentName + " (" + x.ScheduleName + "), " + strings.ReplaceAll(x.Method, "_", " ") + " " + x.Reference
		if reason != "" {
			summary += ". Reason: " + reason
		}
		if utf8.RuneCountInString(summary) > 300 {
			summary = string([]rune(summary)[:299]) + "…"
		}
		_, err := s.Approvals.Submit(ctx, tx, a, approvals.SubmitInput{TypeKey: TypeKey, SubjectID: id, Amount: &rs, Summary: summary})
		return err
	})
	if err != nil {
		return x, err
	}
	return s.Get(ctx, id)
}

// TypeKey is the approval workflow of deciding a declaration (accepting or rejecting it).
const TypeKey = "fee.payment_declaration"

// ApprovePermission is what the approver needs: an Accountant (fee.*.*) or the Admin.
const ApprovePermission = "fee.payment_declarations.edit"

// Register adds the declaration workflow to the registry. fees posts the receipt inside the approving transaction, with
// the declaration's own Idempotency-Key, so the receipt and the decision commit together. Posting more than is owed
// now (paid meanwhile at the counter) refuses the approval with a message; the approver then rejects it.
func Register(reg *approvals.Registry, fees feecollection.Service) error {
	return reg.Register(approvals.Type{
		Key: TypeKey, Title: "Payment declaration",
		Steps: []approvals.Step{{Name: "Approval", Permission: ApprovePermission}},
		Scope: func(_ context.Context, _ pgx.Tx, subjectID string) (string, string, error) {
			return "payment_declaration", subjectID, nil
		},
		OnApproved: func(ctx context.Context, tx pgx.Tx, actor audit.Actor, r approvals.Request) error {
			return approve(ctx, tx, actor, r, fees)
		},
		OnRejected:  sendBack("payment_declarations.approval_rejected"),
		OnCancelled: sendBack("payment_declarations.approval_withdrawn"),
	})
}

func approve(ctx context.Context, tx pgx.Tx, actor audit.Actor, r approvals.Request, fees feecollection.Service) error {
	x, err := scan(tx.QueryRow(ctx, `SELECT `+columns+from+` WHERE d.id::text = $1 FOR UPDATE OF d`, r.SubjectID))
	if err != nil || x.Status != "awaiting_approval" {
		return err
	}
	var declaredBy string
	if err := tx.QueryRow(ctx, `SELECT declared_by::text FROM fee_payment_declarations WHERE id::text = $1`, x.ID).Scan(&declaredBy); err != nil {
		return err
	}
	if x.Proposed != nil && *x.Proposed == "reject" {
		reason := derefStr(x.ProposedReason)
		if _, err := tx.Exec(ctx, `UPDATE fee_payment_declarations SET status = 'rejected', decision_note = $2, proposed = NULL, proposed_reason = NULL, decided_by = $3::uuid, decided_at = now() WHERE id::text = $1`,
			x.ID, reason, actor.UserID); err != nil {
			return err
		}
		if err := notify.Notify(ctx, tx, []string{declaredBy}, notify.Notification{Kind: "fee.declaration_rejected", Title: "Payment not accepted",
			Body: "The school could not accept your payment of " + rupees(x.Amount) + " for " + x.StudentName + " (" + x.AckNo + "): " + reason, Link: "/fee-declarations"}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: "payment_declarations.reject", ResourceType: "payment_declaration", ResourceID: x.ID,
			Before: map[string]any{"status": "awaiting_approval"}, After: map[string]any{"status": "rejected", "reason": reason, "approvalRequestId": r.ID}})
	}
	ref := x.AckNo + " " + x.Reference
	note := "Declared by the parent (" + x.AckNo + ")."
	receiptID, number, err := fees.PostInTx(ctx, tx, actor, "declaration-"+x.ID, feecollection.PostInput{StudentID: x.StudentID, ScheduleID: x.ScheduleID, Method: x.Method,
		Amount: x.Amount, PaidOn: x.PaidOn, Reference: &ref, Note: &note})
	var fe crud.FieldErrors
	if errors.As(err, &fe) && len(fe) > 0 {
		return approvals.ConflictError{Message: "The receipt cannot be posted: " + fe[0].Message + " Reject this request instead."}
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE fee_payment_declarations SET status = 'accepted', receipt_id = $2::uuid, proposed = NULL, proposed_reason = NULL, decided_by = $3::uuid, decided_at = now() WHERE id::text = $1`, x.ID, receiptID, actor.UserID); err != nil {
		return err
	}
	if err := notify.Notify(ctx, tx, []string{declaredBy}, notify.Notification{Kind: "fee.declaration_accepted", Title: "Payment accepted",
		Body: "The school accepted your payment of " + rupees(x.Amount) + " for " + x.StudentName + " (" + x.ScheduleName + "). Receipt " + number + ".", Link: "/fee-declarations"}); err != nil {
		return err
	}
	return audit.Record(ctx, tx, actor, audit.Entry{Action: "payment_declarations.accept", ResourceType: "payment_declaration", ResourceID: x.ID,
		Before: map[string]any{"status": "awaiting_approval"}, After: map[string]any{"status": "accepted", "receiptId": receiptID, "approvalRequestId": r.ID}})
}

// sendBack returns a declaration waiting for approval to awaiting_review, so staff can check it again or reject it.
func sendBack(action string) approvals.Hook {
	return func(ctx context.Context, tx pgx.Tx, actor audit.Actor, r approvals.Request) error {
		tag, err := tx.Exec(ctx, `UPDATE fee_payment_declarations SET status = 'awaiting_review', proposed = NULL, proposed_reason = NULL WHERE id::text = $1 AND status = 'awaiting_approval'`, r.SubjectID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: action, ResourceType: "payment_declaration", ResourceID: r.SubjectID,
			Before: map[string]any{"status": "awaiting_approval"}, After: map[string]any{"status": "awaiting_review", "approvalRequestId": r.ID}})
	}
}

// rupees writes paise as Rs 1,250.50 for messages.
func rupees(paise int) string {
	whole, frac := paise/100, paise%100
	s := strconv.Itoa(whole)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		s = strings.Join(append(parts, tail), ",")
	}
	if frac > 0 {
		s += "." + strconv.Itoa(100 + frac)[1:]
	}
	return "Rs " + s
}

func derefStr(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
