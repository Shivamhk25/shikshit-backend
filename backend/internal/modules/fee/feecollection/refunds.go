package feecollection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Payment refunds (FEE-16). A cancellation voids a whole receipt: what it paid is owed again (dues leave cancelled
// receipts out). A refund gives back money on refundable fee types only, at most what the receipt paid on each, less
// earlier refunds: the fee stays settled. Late fees are never refunded. A cancelled receipt takes no refund, and a
// receipt with a refund cannot be cancelled. Refunds are numbered RFD-<year>-NNNNNN and cannot be changed.
//
// Every refund and cancellation is first requested and needs a second person's approval (founder: another Accountant;
// the approval engine never lets the requester decide). Only an approved one changes money. A requested one already
// counts against what may be refunded and blocks a cancellation, so open requests can never give back more than was
// paid; a rejected or withdrawn one frees that again.

// RefundMethods are the ways money can be given back.
var RefundMethods = []string{"cash", "upi", "card", "cheque", "bank_transfer"}

// ErrRefundKeyReused is returned when an Idempotency-Key is sent again with a different refund.
var ErrRefundKeyReused = errors.New("feecollection: idempotency key reused with a different refund")

// RefundLineInput is the money given back on one fee type.
type RefundLineInput struct {
	FeeTypeID string `json:"feeTypeId"`
	Amount    int    `json:"amount"`
}

// RefundInput is a refund or cancellation request.
type RefundInput struct {
	ReceiptID, Kind, RefundedOn, Method, Reason string
	Reference                                   *string
	Lines                                       []RefundLineInput
}

// RefundLine is one fee head of a refund.
type RefundLine struct {
	FeeTypeID, Name string
	Amount          int
}

// Refund is a posted refund or cancellation.
type Refund struct {
	ID, Number, ReceiptID, ReceiptNumber, StudentID, StudentName, RegistrationCode, YearName string
	Kind, RefundedOn, Method, Reason, Status                                                 string
	Reference, RefundedBy, DecidedBy                                                         *string
	Amount                                                                                   int
	Lines                                                                                    []RefundLine
	CreatedAt                                                                                time.Time
}

// RefundableLine is what a receipt paid on one fee type and how much of it can still be given back.
type RefundableLine struct {
	FeeTypeID, Name            string
	IsRefundable               bool
	Paid, Refunded, Refundable int
}

// RefundOptions says what can still be done with a receipt.
type RefundOptions struct {
	ReceiptID, Number string
	Amount, Refunded  int
	Cancelled         bool
	Cancellable       bool
	Lines             []RefundableLine
}

func normaliseRefund(in RefundInput, today string) (RefundInput, error) {
	var errs crud.FieldErrors
	in.ReceiptID, in.Kind, in.RefundedOn, in.Method, in.Reason = strings.TrimSpace(in.ReceiptID), strings.TrimSpace(in.Kind), strings.TrimSpace(in.RefundedOn), strings.TrimSpace(in.Method), strings.TrimSpace(in.Reason)
	in.Reference = crud.TrimPtr(in.Reference)
	if in.RefundedOn == "" {
		in.RefundedOn = today
	}
	if in.ReceiptID == "" {
		errs.Add("receiptId", "required", "Choose the payment to refund.")
	}
	errs.Choice("kind", in.Kind, "refund", "cancellation")
	if _, err := time.Parse("2006-01-02", in.RefundedOn); err != nil {
		errs.Add("refundedOn", "invalid_date", "Enter the date as YYYY-MM-DD.")
	} else if in.RefundedOn > today {
		errs.Add("refundedOn", "in_future", "The refund date cannot be in the future.")
	}
	errs.Choice("method", in.Method, RefundMethods...)
	if (in.Method == "cheque" || in.Method == "bank_transfer") && in.Reference == nil {
		errs.Add("reference", "required", "Enter the cheque number or bank transfer reference.")
	}
	errs.Optional("reference", "reference", in.Reference, 100)
	errs.Required("reason", "the reason", in.Reason, 500)
	switch in.Kind {
	case "cancellation":
		if len(in.Lines) > 0 {
			errs.Add("lines", "not_allowed", "A cancellation gives back the whole payment; leave the fee lines out.")
		}
	case "refund":
		if len(in.Lines) == 0 {
			errs.Add("lines", "required", "Choose at least one fee to refund.")
		}
		seen := map[string]bool{}
		for i, l := range in.Lines {
			in.Lines[i].FeeTypeID = strings.TrimSpace(l.FeeTypeID)
			if seen[in.Lines[i].FeeTypeID] {
				errs.Add("lines", "duplicate", "Each fee can appear once.")
			}
			seen[in.Lines[i].FeeTypeID] = true
			if l.Amount <= 0 || l.Amount > 1_000_000_000 {
				errs.Add("lines", "out_of_range", "Each refund amount must be above zero.")
			}
		}
	}
	return in, errs.OrNil()
}

// refundOpen is a refund f that is requested or approved: it holds its money back from other requests.
const refundOpen = `f.status IN ('requested', 'approved')`

// options works out, inside tx, what a receipt paid per fee type and what is still refundable. Requested refunds and
// cancellations count as if given, so they cannot be asked for twice.
func options(ctx context.Context, tx pgx.Tx, receiptID string) (RefundOptions, error) {
	o := RefundOptions{ReceiptID: receiptID, Lines: []RefundableLine{}}
	err := tx.QueryRow(ctx, `SELECT r.receipt_no, r.amount,
			EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation' AND `+refundOpen+`),
			COALESCE((SELECT sum(f.amount) FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'refund' AND `+refundOpen+`), 0)
		FROM fee_receipts r WHERE r.id::text = $1`, receiptID).Scan(&o.Number, &o.Amount, &o.Cancelled, &o.Refunded)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, crud.FieldErrors{{Field: "receiptId", Code: "not_found", Message: "This payment does not exist."}}
	}
	if err != nil {
		return o, err
	}
	o.Cancellable = !o.Cancelled && o.Refunded == 0
	rows, err := tx.Query(ctx, `SELECT l.fee_type_id::text, ft.name, ft.is_refundable, l.amount,
			COALESCE((SELECT sum(x.amount) FROM fee_refund_lines x JOIN fee_refunds f ON f.tenant_id = x.tenant_id AND f.id = x.refund_id
				WHERE f.receipt_id = l.receipt_id AND x.fee_type_id = l.fee_type_id AND `+refundOpen+`), 0)
		FROM fee_receipt_lines l JOIN fee_types ft ON ft.tenant_id = l.tenant_id AND ft.id = l.fee_type_id
		WHERE l.receipt_id::text = $1 AND l.kind = 'fee' ORDER BY ft.name, l.fee_type_id`, receiptID)
	if err != nil {
		return o, err
	}
	defer rows.Close()
	for rows.Next() {
		var l RefundableLine
		if err := rows.Scan(&l.FeeTypeID, &l.Name, &l.IsRefundable, &l.Paid, &l.Refunded); err != nil {
			return o, err
		}
		if l.IsRefundable && !o.Cancelled {
			l.Refundable = l.Paid - l.Refunded
		}
		o.Lines = append(o.Lines, l)
	}
	return o, rows.Err()
}

// RefundOptions returns what can still be given back on a receipt.
func (s Service) RefundOptions(ctx context.Context, receiptID string) (RefundOptions, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return RefundOptions{}, ErrNotFound
	}
	var o RefundOptions
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		o, err = options(ctx, tx, receiptID)
		var fe crud.FieldErrors
		if errors.As(err, &fe) {
			return ErrNotFound
		}
		return err
	})
	return o, err
}

// PostRefund gives money back against a receipt, in one transaction with the student locked (so two desks take turns).
// Sending the same key and refund again returns the first one (replayed = true).
func (s Service) PostRefund(ctx context.Context, a audit.Actor, key string, in RefundInput) (Refund, bool, error) {
	key = strings.TrimSpace(key)
	if len(key) < 8 || len(key) > 128 {
		return Refund{}, false, crud.FieldErrors{{Field: "Idempotency-Key", Code: "invalid", Message: "Send an Idempotency-Key header of 8 to 128 characters."}}
	}
	if _, limited := scope.ClassSections(ctx); limited {
		return Refund{}, false, ErrNotFound
	}
	in, err := normaliseRefund(in, Today(time.Now()))
	if err != nil {
		return Refund{}, false, err
	}
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	var id string
	replayed := false
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var studentID, yearID, paidOn string
		err := tx.QueryRow(ctx, `SELECT student_id::text, year_id::text, paid_on::text FROM fee_receipts WHERE id::text = $1`, in.ReceiptID).Scan(&studentID, &yearID, &paidOn)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "receiptId", Code: "not_found", Message: "This payment does not exist."}}
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM students WHERE id::text = $1 FOR UPDATE`, studentID); err != nil {
			return err
		}
		var oldHash string
		err = tx.QueryRow(ctx, `SELECT id::text, request_hash FROM fee_refunds WHERE idempotency_key = $1`, key).Scan(&id, &oldHash)
		if err == nil {
			if oldHash != hash {
				return ErrRefundKeyReused
			}
			replayed = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if in.RefundedOn < paidOn {
			return crud.FieldErrors{{Field: "refundedOn", Code: "before_payment", Message: "The refund date cannot be before the payment (" + paidOn + ")."}}
		}
		o, err := options(ctx, tx, in.ReceiptID)
		if err != nil {
			return err
		}
		if o.Cancelled {
			return crud.FieldErrors{{Field: "receiptId", Code: "cancelled", Message: "This payment is already cancelled, or its cancellation is waiting for approval."}}
		}
		amount := 0
		if in.Kind == "cancellation" {
			if !o.Cancellable {
				return crud.FieldErrors{{Field: "kind", Code: "has_refunds", Message: "Part of this payment was already refunded (or a refund is waiting for approval), so it cannot be cancelled."}}
			}
			amount = o.Amount
		} else {
			byType := map[string]RefundableLine{}
			for _, l := range o.Lines {
				byType[l.FeeTypeID] = l
			}
			for _, l := range in.Lines {
				have, ok := byType[l.FeeTypeID]
				switch {
				case !ok:
					return crud.FieldErrors{{Field: "lines", Code: "not_on_receipt", Message: "This payment did not pay that fee."}}
				case !have.IsRefundable:
					return crud.FieldErrors{{Field: "lines", Code: "not_refundable", Message: have.Name + " is not refundable."}}
				case l.Amount > have.Refundable:
					return crud.FieldErrors{{Field: "lines", Code: "more_than_paid", Message: "At most " + rupees(have.Refundable) + " of " + have.Name + " can be refunded."}}
				}
				amount += l.Amount
			}
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if err := tx.QueryRow(ctx, `INSERT INTO fee_refunds (tenant_id, receipt_id, year_id, student_id, refund_no, kind, amount, refunded_on, method, reference, reason, refunded_by, idempotency_key, request_hash)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, '', $5, $6, $7::date, $8, $9, $10, $11::uuid, $12, $13) RETURNING id::text`,
			tn.ID, in.ReceiptID, yearID, studentID, in.Kind, amount, in.RefundedOn, in.Method, in.Reference, in.Reason, a.UserID, key, hash).Scan(&id); err != nil {
			return err
		}
		for _, l := range in.Lines {
			if _, err := tx.Exec(ctx, `INSERT INTO fee_refund_lines (tenant_id, refund_id, fee_type_id, amount) VALUES ($1, $2::uuid, $3::uuid, $4)`, tn.ID, id, l.FeeTypeID, l.Amount); err != nil {
				return err
			}
		}
		var number string
		if err := tx.QueryRow(ctx, `SELECT refund_no FROM fee_refunds WHERE id::text = $1`, id).Scan(&number); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "fee_refunds.create", ResourceType: "fee_refund", ResourceID: id,
			After: map[string]any{"number": number, "receiptId": in.ReceiptID, "kind": in.Kind, "amount": amount, "method": in.Method, "refundedOn": in.RefundedOn, "reason": in.Reason}}); err != nil {
			return err
		}
		what := "Refund"
		if in.Kind == "cancellation" {
			what = "Cancellation"
		}
		rs := float64(amount) / 100
		_, err = s.Approvals.Submit(ctx, tx, a, approvals.SubmitInput{TypeKey: RefundTypeKey, SubjectID: id, Amount: &rs,
			Summary: trunc300(what + " " + number + " of " + rupees(amount) + " on payment " + o.Number + ": " + in.Reason)})
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.ConstraintName == "fee_refunds_key_uq" || pg.ConstraintName == "fee_refunds_one_cancellation_uq") {
		if pg.ConstraintName == "fee_refunds_one_cancellation_uq" {
			return Refund{}, false, crud.FieldErrors{{Field: "receiptId", Code: "cancelled", Message: "This payment is already cancelled, or its cancellation is waiting for approval."}}
		}
		return s.replayRefund(ctx, key, hash)
	}
	if err != nil {
		return Refund{}, false, err
	}
	r, err := s.Refund(ctx, id)
	return r, replayed, err
}

func (s Service) replayRefund(ctx context.Context, key, hash string) (Refund, bool, error) {
	var id, old string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, request_hash FROM fee_refunds WHERE idempotency_key = $1`, key).Scan(&id, &old)
	})
	if err != nil {
		return Refund{}, false, err
	}
	if old != hash {
		return Refund{}, false, ErrRefundKeyReused
	}
	r, err := s.Refund(ctx, id)
	return r, true, err
}

const refundColumns = `f.id::text, f.refund_no, f.receipt_id::text, r.receipt_no, f.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) AS student_name,
	st.registration_code, (SELECT y.name FROM academic_years y WHERE y.tenant_id = f.tenant_id AND y.id = f.year_id), f.kind, f.refunded_on::text, f.method, f.reason,
	f.reference, (SELECT u.display_name FROM users u WHERE u.tenant_id = f.tenant_id AND u.id = f.refunded_by), f.amount, f.created_at, f.status,
	(SELECT u.display_name FROM users u WHERE u.tenant_id = f.tenant_id AND u.id = f.decided_by)`

const refundFrom = ` FROM fee_refunds f JOIN fee_receipts r ON r.tenant_id = f.tenant_id AND r.id = f.receipt_id
	JOIN students st ON st.tenant_id = f.tenant_id AND st.id = f.student_id`

func scanRefund(row pgx.Row) (Refund, error) {
	var f Refund
	err := row.Scan(&f.ID, &f.Number, &f.ReceiptID, &f.ReceiptNumber, &f.StudentID, &f.StudentName, &f.RegistrationCode, &f.YearName, &f.Kind,
		&f.RefundedOn, &f.Method, &f.Reason, &f.Reference, &f.RefundedBy, &f.Amount, &f.CreatedAt, &f.Status, &f.DecidedBy)
	return f, err
}

// Refund returns one refund with its lines.
func (s Service) Refund(ctx context.Context, id string) (Refund, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Refund{}, ErrNotFound
	}
	var f Refund
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		f, err = scanRefund(tx.QueryRow(ctx, `SELECT `+refundColumns+refundFrom+` WHERE f.id::text = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		f.Lines = []RefundLine{}
		rows, err := tx.Query(ctx, `SELECT x.fee_type_id::text, ft.name, x.amount FROM fee_refund_lines x JOIN fee_types ft ON ft.tenant_id = x.tenant_id AND ft.id = x.fee_type_id
			WHERE x.refund_id::text = $1 ORDER BY ft.name`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l RefundLine
			if err := rows.Scan(&l.FeeTypeID, &l.Name, &l.Amount); err != nil {
				return err
			}
			f.Lines = append(f.Lines, l)
		}
		return rows.Err()
	})
	return f, err
}

// RefundFilter narrows the refunds list. From and To bound the refund day (inclusive). Status is requested, approved,
// rejected or cancelled.
type RefundFilter struct{ StudentID, ReceiptID, Kind, From, To, Status string }

// RefundPage is one page of refunds plus the sum of every approved match, in paise.
type RefundPage struct {
	crud.Page[Refund]
	TotalAmount int
}

// RefundSortKeys are the sort keys clients may use.
var RefundSortKeys = crud.Sorts{"number": "f.refund_no", "refundedOn": "f.refunded_on", "amount": "f.amount", "studentName": "student_name", "createdAt": "f.created_at"}

// RefundDefaultSort lists the newest first.
const RefundDefaultSort = "-createdAt"

// Refunds returns one page of refunds and cancellations (without their lines).
func (s Service) Refunds(ctx context.Context, q crud.ListQuery, f RefundFilter) (RefundPage, error) {
	out := RefundPage{Page: crud.Page[Refund]{Items: []Refund{}, Page: q.Page, Size: q.Size}}
	if _, limited := scope.ClassSections(ctx); limited {
		return out, nil
	}
	var errs crud.FieldErrors
	if f.Kind != "" {
		errs.Choice("kind", f.Kind, "refund", "cancellation")
	}
	if f.Status != "" {
		errs.Choice("status", f.Status, "requested", "approved", "rejected", "cancelled")
	}
	if f.From != "" && f.To != "" && f.To < f.From {
		errs.Add("to", "before_start", "The end date cannot be before the start date.")
	}
	if err := errs.OrNil(); err != nil {
		return out, err
	}
	var where []string
	var args []any
	for _, c := range []struct{ cond, v string }{
		{"f.student_id::text = ?", f.StudentID}, {"f.receipt_id::text = ?", f.ReceiptID}, {"f.kind = ?", f.Kind},
		{"f.refunded_on >= ?::date", f.From}, {"f.refunded_on <= ?::date", f.To}, {"f.status = ?", f.Status},
	} {
		if c.v != "" {
			args = append(args, c.v)
			where = append(where, strings.ReplaceAll(c.cond, "?", "$"+strconv.Itoa(len(args))))
		}
	}
	if q.Search != "" {
		args = append(args, crud.LikePattern(q.Search))
		n := "$" + strconv.Itoa(len(args))
		where = append(where, `(f.refund_no ILIKE `+n+` ESCAPE '\' OR r.receipt_no ILIKE `+n+` ESCAPE '\' OR st.registration_code ILIKE `+n+` ESCAPE '\'
			OR (st.first_name || ' ' || COALESCE(st.last_name, '')) ILIKE `+n+` ESCAPE '\')`)
	}
	cond := "TRUE"
	if len(where) > 0 {
		cond = strings.Join(where, " AND ")
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(f.amount) FILTER (WHERE f.status = 'approved'), 0)`+refundFrom+` WHERE `+cond, args...).Scan(&out.Total, &out.TotalAmount); err != nil {
			return err
		}
		order := q.OrderBy
		if order == "" {
			order = "f.created_at DESC"
		}
		rows, err := tx.Query(ctx, `SELECT `+refundColumns+refundFrom+` WHERE `+cond+` ORDER BY `+order+`, f.id LIMIT `+strconv.Itoa(q.Size)+` OFFSET `+strconv.Itoa(q.Offset()), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRefund(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, r)
		}
		return rows.Err()
	})
	return out, err
}
