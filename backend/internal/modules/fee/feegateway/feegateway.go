// Package feegateway implements FEE-04 Payment Gateway Status: online fee payments a parent starts through the
// payment gateway (payments.Provider), and the staff screen that looks one up and asks the gateway again. Once the
// gateway says paid, a normal receipt is posted (method online) so dues include it.
package feegateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/payments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned for a payment (or child) the caller may not see.
var ErrNotFound = resource.ErrNotFound

// ErrKeyReused is returned when an Idempotency-Key is sent again with a different payment.
var ErrKeyReused = errors.New("feegateway: idempotency key reused with a different payment")

// ErrNotSandbox is returned when settling by hand is asked of a real gateway.
var ErrNotSandbox = errors.New("feegateway: only sandbox payments can be settled by hand")

// Input is what a parent asks to pay online.
type Input struct {
	StudentID  string `json:"studentId"`
	ScheduleID string `json:"scheduleId"`
	Amount     int    `json:"amount"`
}

// Payment is a gateway payment as the API shows it.
type Payment struct {
	ID, Ref, Provider, StudentID, StudentName, RegistrationCode, ScheduleID, ScheduleName, Status string
	CheckoutURL, FailureReason, ReviewNote, ReceiptID, ReceiptNumber, InitiatedBy                 *string
	PaidAt, CheckedAt                                                                             *time.Time
	Amount                                                                                        int
	CreatedAt                                                                                     time.Time
}

// Filter narrows the staff list. NeedsReview keeps paid payments with no receipt.
type Filter struct {
	Status      string
	NeedsReview bool
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"createdAt": "g.created_at", "amount": "g.amount", "studentName": "student_name"}

// DefaultSort lists the newest first.
const DefaultSort = "-createdAt"

// Service reads and writes gateway payments.
type Service struct {
	DB       tenancy.Beginner
	Fees     feecollection.Service
	Provider payments.Provider
}

const columns = `g.id::text, g.ref, g.provider, g.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) AS student_name, st.registration_code,
	g.schedule_id::text, fs.name, g.status, g.checkout_url, g.failure_reason, g.review_note, g.receipt_id::text,
	(SELECT r.receipt_no FROM fee_receipts r WHERE r.tenant_id = g.tenant_id AND r.id = g.receipt_id),
	(SELECT u.display_name FROM users u WHERE u.tenant_id = g.tenant_id AND u.id = g.initiated_by), g.paid_at, g.checked_at, g.amount, g.created_at`

const from = ` FROM fee_gateway_payments g
	JOIN students st ON st.tenant_id = g.tenant_id AND st.id = g.student_id
	JOIN fee_schedules fs ON fs.tenant_id = g.tenant_id AND fs.id = g.schedule_id`

func scan(row pgx.Row) (Payment, error) {
	var p Payment
	err := row.Scan(&p.ID, &p.Ref, &p.Provider, &p.StudentID, &p.StudentName, &p.RegistrationCode, &p.ScheduleID, &p.ScheduleName, &p.Status,
		&p.CheckoutURL, &p.FailureReason, &p.ReviewNote, &p.ReceiptID, &p.ReceiptNumber, &p.InitiatedBy, &p.PaidAt, &p.CheckedAt, &p.Amount, &p.CreatedAt)
	return p, err
}

func (s Service) read(ctx context.Context, where string, args ...any) (Payment, error) {
	var p Payment
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = scan(tx.QueryRow(ctx, `SELECT `+columns+from+` WHERE `+where, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return p, err
}

func newRef() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "GW-" + strings.ToUpper(hex.EncodeToString(b))
}

// ---- parent side

// Start creates an online payment for one of the signed-in parent's children (at most what is owed today) and asks
// the gateway for a checkout page. Sending the same key and request again returns the first payment.
func (s Service) Start(ctx context.Context, a audit.Actor, userID, key string, in Input) (Payment, bool, error) {
	key = strings.TrimSpace(key)
	if len(key) < 8 || len(key) > 128 {
		return Payment{}, false, crud.FieldErrors{{Field: "Idempotency-Key", Code: "invalid", Message: "Send an Idempotency-Key header of 8 to 128 characters."}}
	}
	in.StudentID, in.ScheduleID = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.ScheduleID)
	if in.Amount <= 0 || in.Amount > 1_000_000_000 {
		return Payment{}, false, crud.FieldErrors{{Field: "amount", Code: "out_of_range", Message: "Enter the amount to pay."}}
	}
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	var existing, oldHash string
	var child bool
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students s WHERE s.id::text = $2 AND s.deleted_at IS NULL AND `+stuscope.ChildOfAccount("s.id", "$1")+`)`, userID, in.StudentID).Scan(&child); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT id::text, request_hash FROM fee_gateway_payments WHERE idempotency_key = $1 AND initiated_by::text = $2`, key, userID).Scan(&existing, &oldHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return Payment{}, false, err
	}
	if existing != "" {
		if oldHash != hash {
			return Payment{}, false, ErrKeyReused
		}
		p, err := s.read(ctx, `g.id::text = $1`, existing)
		return p, true, err
	}
	if !child {
		return Payment{}, false, crud.FieldErrors{{Field: "studentId", Code: "not_found", Message: "This child is not linked to your account."}}
	}
	dues, err := s.Fees.Dues(ctx, in.ScheduleID, in.StudentID, "")
	if err != nil {
		return Payment{}, false, err
	}
	if dues.TotalDue == 0 {
		return Payment{}, false, crud.FieldErrors{{Field: "scheduleId", Code: "nothing_due", Message: "Nothing is owed for this fee schedule."}}
	}
	if in.Amount > dues.TotalDue {
		return Payment{}, false, crud.FieldErrors{{Field: "amount", Code: "more_than_due", Message: "This is more than is owed."}}
	}
	ref := newRef()
	var id string
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if err := tx.QueryRow(ctx, `INSERT INTO fee_gateway_payments (tenant_id, ref, provider, student_id, schedule_id, amount, initiated_by, idempotency_key, request_hash)
			VALUES ($1, $2, $3, $4::uuid, $5::uuid, $6, $7::uuid, $8, $9) RETURNING id::text`,
			tn.ID, ref, s.Provider.Name(), in.StudentID, in.ScheduleID, in.Amount, userID, key, hash).Scan(&id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "gateway_payments.create", ResourceType: "gateway_payment", ResourceID: id,
			After: map[string]any{"ref": ref, "studentId": in.StudentID, "scheduleId": in.ScheduleID, "amount": in.Amount, "provider": s.Provider.Name()}})
	})
	if err != nil {
		return Payment{}, false, err
	}
	url, oerr := s.Provider.CreateOrder(ctx, payments.Order{Ref: ref, Amount: in.Amount, Description: dues.ScheduleName + " for " + dues.StudentName})
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if oerr != nil {
			_, err := tx.Exec(ctx, `UPDATE fee_gateway_payments SET status = 'failed', failure_reason = 'The payment gateway could not start the payment.' WHERE id::text = $1`, id)
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE fee_gateway_payments SET checkout_url = $2 WHERE id::text = $1`, id, url)
		return err
	})
	if err != nil {
		return Payment{}, false, err
	}
	p, err := s.read(ctx, `g.id::text = $1`, id)
	return p, false, err
}

// Mine lists the online payments for the signed-in parent's children, newest first.
func (s Service) Mine(ctx context.Context, userID string) ([]Payment, error) {
	out := []Payment{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+from+` WHERE g.student_id IN (SELECT s.id FROM students s WHERE `+stuscope.ChildOfAccount("s.id", "$1")+`) ORDER BY g.created_at DESC, g.id LIMIT 200`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// ---- staff side

// Get returns one payment by id, or by its GW- reference. Tenant-wide grants only.
func (s Service) Get(ctx context.Context, idOrRef string) (Payment, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Payment{}, ErrNotFound
	}
	return s.read(ctx, `(g.id::text = $1 OR g.ref = upper($1))`, strings.TrimSpace(idOrRef))
}

// List returns one page of gateway payments. Tenant-wide grants only.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Payment], error) {
	out := crud.Page[Payment]{Items: []Payment{}, Page: q.Page, Size: q.Size}
	if _, limited := scope.ClassSections(ctx); limited {
		return out, nil
	}
	var where []string
	var args []any
	if f.Status != "" {
		var errs crud.FieldErrors
		errs.Choice("status", f.Status, payments.Pending, payments.Paid, payments.Failed)
		if err := errs.OrNil(); err != nil {
			return out, err
		}
		args = append(args, f.Status)
		where = append(where, "g.status = $"+strconv.Itoa(len(args)))
	}
	if f.NeedsReview {
		where = append(where, "g.status = 'paid' AND g.receipt_id IS NULL")
	}
	if q.Search != "" {
		args = append(args, crud.LikePattern(q.Search))
		n := "$" + strconv.Itoa(len(args))
		where = append(where, `(g.ref ILIKE `+n+` ESCAPE '\' OR st.registration_code ILIKE `+n+` ESCAPE '\' OR (st.first_name || ' ' || COALESCE(st.last_name, '')) ILIKE `+n+` ESCAPE '\')`)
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
			order = "g.created_at DESC"
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+from+` WHERE `+cond+` ORDER BY `+order+`, g.id LIMIT `+strconv.Itoa(q.Size)+` OFFSET `+strconv.Itoa(q.Offset()), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scan(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, p)
		}
		return rows.Err()
	})
	return out, err
}

// Check asks the gateway again and records what it says. Once paid, it posts the receipt (idempotent on the payment,
// so checking twice posts one receipt). A paid payment that cannot be posted any more keeps a review note.
func (s Service) Check(ctx context.Context, a audit.Actor, id string) (Payment, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return p, err
	}
	if p.ReceiptID != nil {
		return p, nil
	}
	res, err := s.Provider.Status(ctx, p.Ref)
	if errors.Is(err, payments.ErrUnknownOrder) {
		res = payments.Result{Status: p.Status}
		if p.Status == payments.Pending {
			res = payments.Result{Status: payments.Failed, Reason: "The payment gateway has no record of this payment."}
		}
	} else if err != nil {
		return p, err
	}
	if p.Status == payments.Paid && res.Status != payments.Paid {
		res = payments.Result{Status: payments.Paid, PaidAt: p.PaidAt} // paid stays paid
	}
	var receiptID, reviewNote *string
	if res.Status == payments.Paid {
		paidOn := feecollection.Today(*res.PaidAt)
		ref := p.Ref
		note := "Paid online (" + s.Provider.Name() + ")."
		r, _, perr := s.Fees.PostInternal(ctx, a, "gateway-"+p.ID, feecollection.PostInput{StudentID: p.StudentID, ScheduleID: p.ScheduleID, Method: "online",
			Amount: p.Amount, PaidOn: paidOn, Reference: &ref, Note: &note})
		var fe crud.FieldErrors
		switch {
		case perr == nil:
			receiptID = &r.ID
		case errors.As(perr, &fe):
			n := "Paid online but no receipt could be posted: " + fe[0].Message + " Give the money back as a refund or contact the parent."
			reviewNote = &n
		default:
			return p, perr
		}
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE fee_gateway_payments SET status = $2, paid_at = COALESCE(paid_at, $3), failure_reason = $4, receipt_id = COALESCE(receipt_id, $5::uuid),
			review_note = $6, checked_at = now() WHERE id::text = $1`, p.ID, res.Status, res.PaidAt, nullIfEmpty(res.Reason), receiptID, reviewNote); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "gateway_payments.check", ResourceType: "gateway_payment", ResourceID: p.ID,
			Before: map[string]any{"status": p.Status}, After: map[string]any{"status": res.Status, "receiptId": receiptID, "reviewNote": reviewNote}})
	})
	if err != nil {
		return p, err
	}
	return s.Get(ctx, p.ID)
}

// SandboxSettle ends a sandbox payment as paid (now) or failed, then checks it, so the flow can be tried without a
// real gateway. Refused when a real gateway is wired in.
func (s Service) SandboxSettle(ctx context.Context, a audit.Actor, id, status string) (Payment, error) {
	sb, ok := s.Provider.(*payments.Sandbox)
	if !ok {
		return Payment{}, ErrNotSandbox
	}
	p, err := s.Get(ctx, id)
	if err != nil {
		return p, err
	}
	if p.Provider != sb.Name() {
		return p, ErrNotSandbox
	}
	if err := sb.Settle(p.Ref, status, time.Now()); err != nil {
		if errors.Is(err, payments.ErrUnknownOrder) {
			return p, crud.FieldErrors{{Field: "status", Code: "unknown_order", Message: "The sandbox has no record of this payment (it forgets them on restart)."}}
		}
		return p, crud.FieldErrors{{Field: "status", Code: "invalid", Message: "Settle as paid or failed."}}
	}
	return s.Check(ctx, a, id)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
