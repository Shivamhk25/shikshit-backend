// Package regpayments implements FEE-02 Registration Payments: the fee taken for an admission registration (the
// application fee). One paid payment per registration, numbered REG-<year>-NNNNNN, idempotent; it cannot be edited,
// only cancelled with a reason. Tenant-wide grants only.
package regpayments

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

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned for a payment that does not exist (or a caller limited to classes or sections).
var ErrNotFound = resource.ErrNotFound

// ErrKeyReused is returned when an Idempotency-Key is sent again with a different payment.
var ErrKeyReused = errors.New("regpayments: idempotency key reused with a different payment")

// Methods are the ways a registration fee can be paid.
var Methods = []string{"cash", "card", "upi", "cheque", "bank_transfer"}

// Input is a registration fee taken at the desk.
type Input struct {
	RegistrationID string  `json:"registrationId"`
	Method         string  `json:"method"`
	PaidOn         string  `json:"paidOn"`
	Amount         int     `json:"amount"`
	Reference      *string `json:"reference"`
	Note           *string `json:"note"`
}

// Payment is a registration payment as the API shows it.
type Payment struct {
	ID, Number, RegistrationID, ApplicationNumber, ApplicantName, ClassName, YearName string
	Method, PaidOn, Status                                                            string
	Reference, Note, CollectedBy, CancelReason                                        *string
	CancelledAt                                                                       *time.Time
	Amount                                                                            int
	CreatedAt                                                                         time.Time
}

// Filter narrows the list. From and To bound the payment day.
type Filter struct{ RegistrationID, YearID, Method, Status, From, To string }

// Page is one page plus the sum of every matching paid payment, in paise.
type Page struct {
	crud.Page[Payment]
	TotalAmount int
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"number": "p.receipt_no", "paidOn": "p.paid_on", "amount": "p.amount", "applicantName": "applicant_name", "createdAt": "p.created_at"}

// DefaultSort lists the newest first.
const DefaultSort = "-createdAt"

// Service reads and writes registration payments.
type Service struct{ DB tenancy.Beginner }

func normalise(in Input, today string) (Input, error) {
	var errs crud.FieldErrors
	in.RegistrationID, in.Method, in.PaidOn = strings.TrimSpace(in.RegistrationID), strings.TrimSpace(in.Method), strings.TrimSpace(in.PaidOn)
	in.Reference, in.Note = crud.TrimPtr(in.Reference), crud.TrimPtr(in.Note)
	if in.PaidOn == "" {
		in.PaidOn = today
	}
	if _, err := time.Parse("2006-01-02", in.PaidOn); err != nil {
		errs.Add("paidOn", "invalid_date", "Enter the date as YYYY-MM-DD.")
	} else if in.PaidOn > today {
		errs.Add("paidOn", "in_future", "The payment date cannot be in the future.")
	}
	errs.Choice("method", in.Method, Methods...)
	if (in.Method == "cheque" || in.Method == "bank_transfer") && in.Reference == nil {
		errs.Add("reference", "required", "Enter the cheque number or bank transfer reference.")
	}
	errs.Optional("reference", "reference", in.Reference, 100)
	errs.Optional("note", "note", in.Note, 500)
	if in.Amount <= 0 || in.Amount > 1_000_000_000 {
		errs.Add("amount", "out_of_range", "Enter an amount above zero.")
	}
	return in, errs.OrNil()
}

// Post takes a registration fee. Sending the same key and payment again returns the first one (replayed = true).
func (s Service) Post(ctx context.Context, a audit.Actor, key string, in Input) (Payment, bool, error) {
	key = strings.TrimSpace(key)
	if len(key) < 8 || len(key) > 128 {
		return Payment{}, false, crud.FieldErrors{{Field: "Idempotency-Key", Code: "invalid", Message: "Send an Idempotency-Key header of 8 to 128 characters."}}
	}
	if _, limited := scope.ClassSections(ctx); limited {
		return Payment{}, false, ErrNotFound
	}
	in, err := normalise(in, feecollection.Today(time.Now()))
	if err != nil {
		return Payment{}, false, err
	}
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	var id string
	replayed := false
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var yearID, status string
		err := tx.QueryRow(ctx, `SELECT year_id::text, status FROM student_registrations WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, in.RegistrationID).Scan(&yearID, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "registrationId", Code: "not_found", Message: "This registration does not exist."}}
		}
		if err != nil {
			return err
		}
		var old string
		err = tx.QueryRow(ctx, `SELECT id::text, request_hash FROM registration_payments WHERE idempotency_key = $1`, key).Scan(&id, &old)
		if err == nil {
			if old != hash {
				return ErrKeyReused
			}
			replayed = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if status == "rejected" || status == "withdrawn" {
			return crud.FieldErrors{{Field: "registrationId", Code: "closed", Message: "This registration was " + status + "; no fee can be taken for it."}}
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if err := tx.QueryRow(ctx, `INSERT INTO registration_payments (tenant_id, registration_id, year_id, receipt_no, amount, method, reference, paid_on, note, collected_by, idempotency_key, request_hash)
			VALUES ($1, $2::uuid, $3::uuid, '', $4, $5, $6, $7::date, $8, $9::uuid, $10, $11) RETURNING id::text`,
			tn.ID, in.RegistrationID, yearID, in.Amount, in.Method, in.Reference, in.PaidOn, in.Note, a.UserID, key, hash).Scan(&id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "registration_payments.create", ResourceType: "registration_payment", ResourceID: id,
			After: map[string]any{"registrationId": in.RegistrationID, "amount": in.Amount, "method": in.Method, "paidOn": in.PaidOn}})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.ConstraintName {
		case "registration_payments_one_paid_uq":
			return Payment{}, false, crud.FieldErrors{{Field: "registrationId", Code: "already_paid", Message: "The registration fee was already taken. Cancel that payment first to take a new one."}}
		case "registration_payments_key_uq":
			return Payment{}, false, ErrKeyReused
		}
	}
	if err != nil {
		return Payment{}, false, err
	}
	p, err := s.Get(ctx, id)
	return p, replayed, err
}

// Cancel voids a paid registration payment with a reason.
func (s Service) Cancel(ctx context.Context, a audit.Actor, id, reason string) (Payment, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Payment{}, ErrNotFound
	}
	reason = strings.TrimSpace(reason)
	var errs crud.FieldErrors
	errs.Required("reason", "the reason", reason, 500)
	if err := errs.OrNil(); err != nil {
		return Payment{}, err
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM registration_payments WHERE id::text = $1 FOR UPDATE`, id).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "paid" {
			return crud.FieldErrors{{Field: "status", Code: "cancelled", Message: "This payment is already cancelled."}}
		}
		if _, err := tx.Exec(ctx, `UPDATE registration_payments SET status = 'cancelled', cancelled_at = now(), cancelled_by = $2::uuid, cancel_reason = $3 WHERE id::text = $1`, id, a.UserID, reason); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "registration_payments.cancel", ResourceType: "registration_payment", ResourceID: id,
			Before: map[string]any{"status": "paid"}, After: map[string]any{"status": "cancelled", "reason": reason}})
	})
	if err != nil {
		return Payment{}, err
	}
	return s.Get(ctx, id)
}

const columns = `p.id::text, p.receipt_no, p.registration_id::text, r.application_number,
	btrim(r.first_name || ' ' || COALESCE(r.last_name, '')) AS applicant_name, c.name, y.name, p.method, p.paid_on::text, p.status,
	p.reference, p.note, (SELECT u.display_name FROM users u WHERE u.tenant_id = p.tenant_id AND u.id = p.collected_by), p.cancel_reason, p.cancelled_at, p.amount, p.created_at`

const from = ` FROM registration_payments p
	JOIN student_registrations r ON r.tenant_id = p.tenant_id AND r.id = p.registration_id
	JOIN classes c ON c.tenant_id = r.tenant_id AND c.id = r.class_id
	JOIN academic_years y ON y.tenant_id = p.tenant_id AND y.id = p.year_id`

func scan(row pgx.Row) (Payment, error) {
	var p Payment
	err := row.Scan(&p.ID, &p.Number, &p.RegistrationID, &p.ApplicationNumber, &p.ApplicantName, &p.ClassName, &p.YearName, &p.Method, &p.PaidOn, &p.Status,
		&p.Reference, &p.Note, &p.CollectedBy, &p.CancelReason, &p.CancelledAt, &p.Amount, &p.CreatedAt)
	return p, err
}

// Get returns one payment.
func (s Service) Get(ctx context.Context, id string) (Payment, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Payment{}, ErrNotFound
	}
	var p Payment
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = scan(tx.QueryRow(ctx, `SELECT `+columns+from+` WHERE p.id::text = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return p, err
}

// List returns one page of registration payments, newest first by default.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (Page, error) {
	out := Page{Page: crud.Page[Payment]{Items: []Payment{}, Page: q.Page, Size: q.Size}}
	if _, limited := scope.ClassSections(ctx); limited {
		return out, nil
	}
	var errs crud.FieldErrors
	if f.Method != "" {
		errs.Choice("method", f.Method, Methods...)
	}
	if f.Status != "" {
		errs.Choice("status", f.Status, "paid", "cancelled")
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
		{"p.registration_id::text = ?", f.RegistrationID}, {"p.year_id::text = ?", f.YearID}, {"p.method = ?", f.Method}, {"p.status = ?", f.Status},
		{"p.paid_on >= ?::date", f.From}, {"p.paid_on <= ?::date", f.To},
	} {
		if c.v != "" {
			args = append(args, c.v)
			where = append(where, strings.ReplaceAll(c.cond, "?", "$"+strconv.Itoa(len(args))))
		}
	}
	if q.Search != "" {
		args = append(args, crud.LikePattern(q.Search))
		n := "$" + strconv.Itoa(len(args))
		where = append(where, `(p.receipt_no ILIKE `+n+` ESCAPE '\' OR r.application_number ILIKE `+n+` ESCAPE '\' OR (r.first_name || ' ' || COALESCE(r.last_name, '')) ILIKE `+n+` ESCAPE '\')`)
	}
	cond := "TRUE"
	if len(where) > 0 {
		cond = strings.Join(where, " AND ")
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(p.amount) FILTER (WHERE p.status = 'paid'), 0)`+from+` WHERE `+cond, args...).Scan(&out.Total, &out.TotalAmount); err != nil {
			return err
		}
		order := q.OrderBy
		if order == "" {
			order = "p.created_at DESC"
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+from+` WHERE `+cond+` ORDER BY `+order+`, p.id LIMIT `+strconv.Itoa(q.Size)+` OFFSET `+strconv.Itoa(q.Offset()), args...)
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
