// Package feedeclarations implements FEE-06 Payment Declarations: a parent says they paid a fee outside the counter
// (bank transfer, UPI, cheque) with the reference; fee staff accept it, which posts a normal receipt for the declared
// amount and day, or reject it with a reason. The parent is told either way, in the app.
package feedeclarations

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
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
	Note, DeclaredBy, DecidedBy, DecisionNote, ReceiptID, ReceiptNumber           *string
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

// Service reads and writes declarations. Fees posts the receipt when one is accepted.
type Service struct {
	DB   tenancy.Beginner
	Fees feecollection.Service
}

const columns = `d.id::text, d.ack_no, d.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) AS student_name, st.registration_code,
	d.schedule_id::text, fs.name, d.paid_on::text, d.method, d.reference, d.status, d.note,
	(SELECT u.display_name FROM users u WHERE u.tenant_id = d.tenant_id AND u.id = d.declared_by),
	(SELECT u.display_name FROM users u WHERE u.tenant_id = d.tenant_id AND u.id = d.decided_by),
	d.decision_note, d.receipt_id::text, (SELECT r.receipt_no FROM fee_receipts r WHERE r.tenant_id = d.tenant_id AND r.id = d.receipt_id),
	d.decided_at, d.amount, d.created_at`

const from = ` FROM fee_payment_declarations d
	JOIN students st ON st.tenant_id = d.tenant_id AND st.id = d.student_id
	JOIN fee_schedules fs ON fs.tenant_id = d.tenant_id AND fs.id = d.schedule_id`

func scan(row pgx.Row) (Declaration, error) {
	var x Declaration
	err := row.Scan(&x.ID, &x.AckNo, &x.StudentID, &x.StudentName, &x.RegistrationCode, &x.ScheduleID, &x.ScheduleName, &x.PaidOn, &x.Method, &x.Reference, &x.Status, &x.Note,
		&x.DeclaredBy, &x.DecidedBy, &x.DecisionNote, &x.ReceiptID, &x.ReceiptNumber, &x.DecidedAt, &x.Amount, &x.CreatedAt)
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
		errs.Choice("status", f.Status, "awaiting_review", "accepted", "rejected")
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

// Accept posts a receipt for the declared amount and day, then marks the declaration accepted and tells the parent.
// The receipt's Idempotency-Key comes from the declaration, so accepting twice (or two people at once) posts one
// receipt. More than is owed now (paid meanwhile at the counter) is refused: reject the declaration instead.
func (s Service) Accept(ctx context.Context, a audit.Actor, id string) (Declaration, error) {
	x, err := s.Get(ctx, id)
	if err != nil {
		return x, err
	}
	if err := waiting(x); err != nil {
		return x, err
	}
	ref := x.AckNo + " " + x.Reference
	note := "Declared by the parent (" + x.AckNo + ")."
	r, _, err := s.Fees.PostInternal(ctx, a, "declaration-"+x.ID, feecollection.PostInput{StudentID: x.StudentID, ScheduleID: x.ScheduleID, Method: x.Method,
		Amount: x.Amount, PaidOn: x.PaidOn, Reference: &ref, Note: &note})
	if err != nil {
		return x, err
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		var declaredBy string
		if err := tx.QueryRow(ctx, `SELECT status, declared_by::text FROM fee_payment_declarations WHERE id::text = $1 FOR UPDATE`, id).Scan(&status, &declaredBy); err != nil {
			return err
		}
		if status == "accepted" {
			return nil // someone else finished the same acceptance
		}
		if status != "awaiting_review" {
			return crud.FieldErrors{{Field: "status", Code: "decided", Message: "This declaration was already " + status + "."}}
		}
		if _, err := tx.Exec(ctx, `UPDATE fee_payment_declarations SET status = 'accepted', receipt_id = $2::uuid, decided_by = $3::uuid, decided_at = now() WHERE id::text = $1`, id, r.ID, a.UserID); err != nil {
			return err
		}
		if err := notify.Notify(ctx, tx, []string{declaredBy}, notify.Notification{Kind: "fee.declaration_accepted", Title: "Payment accepted",
			Body: "The school accepted your payment of " + rupees(x.Amount) + " for " + x.StudentName + " (" + x.ScheduleName + "). Receipt " + r.Number + ".", Link: "/fee-declarations"}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "payment_declarations.accept", ResourceType: "payment_declaration", ResourceID: id,
			Before: map[string]any{"status": "awaiting_review"}, After: map[string]any{"status": "accepted", "receiptId": r.ID}})
	})
	if err != nil {
		return x, err
	}
	return s.Get(ctx, id)
}

// Reject records why a declaration was not accepted and tells the parent.
func (s Service) Reject(ctx context.Context, a audit.Actor, id, reason string) (Declaration, error) {
	reason = strings.TrimSpace(reason)
	var errs crud.FieldErrors
	errs.Required("reason", "the reason", reason, 500)
	if err := errs.OrNil(); err != nil {
		return Declaration{}, err
	}
	x, err := s.Get(ctx, id)
	if err != nil {
		return x, err
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var status, declaredBy string
		if err := tx.QueryRow(ctx, `SELECT status, declared_by::text FROM fee_payment_declarations WHERE id::text = $1 FOR UPDATE`, id).Scan(&status, &declaredBy); err != nil {
			return err
		}
		if err := waiting(Declaration{Status: status}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE fee_payment_declarations SET status = 'rejected', decision_note = $2, decided_by = $3::uuid, decided_at = now() WHERE id::text = $1`, id, reason, a.UserID); err != nil {
			return err
		}
		if err := notify.Notify(ctx, tx, []string{declaredBy}, notify.Notification{Kind: "fee.declaration_rejected", Title: "Payment not accepted",
			Body: "The school could not accept your payment of " + rupees(x.Amount) + " for " + x.StudentName + " (" + x.AckNo + "): " + reason, Link: "/fee-declarations"}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "payment_declarations.reject", ResourceType: "payment_declaration", ResourceID: id,
			Before: map[string]any{"status": "awaiting_review"}, After: map[string]any{"status": "rejected", "reason": reason}})
	})
	if err != nil {
		return x, err
	}
	return s.Get(ctx, id)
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
