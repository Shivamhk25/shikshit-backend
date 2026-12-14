package feecollection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Methods are the ways a payment can be taken at the counter.
var Methods = []string{"cash", "card", "upi", "cheque"}

// ErrKeyReused is returned when an Idempotency-Key is sent again with a different payment.
var ErrKeyReused = errors.New("feecollection: idempotency key reused with a different payment")

// PostInput is a counter payment.
type PostInput struct {
	StudentID, ScheduleID, Method, PaidOn string
	Amount                                int
	Reference, Note                       *string
}

// ReceiptLine is one part of a receipt.
type ReceiptLine struct {
	Kind, Label string
	Amount      int
}

// Receipt is a posted payment as the API shows it.
type Receipt struct {
	ID, Number, StudentID, StudentName, RegistrationCode, ClassName, SectionName, SchoolName string
	ScheduleID, ScheduleName, YearName, Method, PaidOn                                       string
	Reference, Note, CollectedBy                                                             *string
	Amount                                                                                   int
	Lines                                                                                    []ReceiptLine
	CreatedAt                                                                                time.Time
}

func normalisePost(in PostInput, today string, methods []string) (PostInput, error) {
	var errs crud.FieldErrors
	in.StudentID, in.ScheduleID, in.Method, in.PaidOn = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.ScheduleID), strings.TrimSpace(in.Method), strings.TrimSpace(in.PaidOn)
	in.Reference, in.Note = crud.TrimPtr(in.Reference), crud.TrimPtr(in.Note)
	if in.PaidOn == "" {
		in.PaidOn = today
	}
	if _, err := time.Parse("2006-01-02", in.PaidOn); err != nil {
		errs.Add("paidOn", "invalid_date", "Enter the date as YYYY-MM-DD.")
	} else if in.PaidOn > today {
		errs.Add("paidOn", "in_future", "The payment date cannot be in the future.")
	}
	errs.Choice("method", in.Method, methods...)
	if in.Method == "cheque" && in.Reference == nil {
		errs.Add("reference", "required", "Enter the cheque number.")
	}
	errs.Optional("reference", "reference", in.Reference, 100)
	errs.Optional("note", "note", in.Note, 500)
	if in.Amount <= 0 || in.Amount > 1_000_000_000 {
		errs.Add("amount", "out_of_range", "Enter an amount above zero.")
	}
	return in, errs.OrNil()
}

func hashOf(in PostInput) string {
	b, _ := json.Marshal(in)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Post takes a counter payment: it locks the student (two counters take turns), works out the dues again, refuses more
// than is owed, splits the amount across late fees then fee heads, and saves a numbered receipt, all in one
// transaction. Sending the same key and payment again returns the first receipt (replayed = true) and charges nothing.
func (s Service) Post(ctx context.Context, a audit.Actor, key string, in PostInput) (Receipt, bool, error) {
	return s.post(ctx, a, key, in, Methods)
}

// InternalMethods are the ways a receipt can also come about: a parent's accepted declaration (FEE-06) or an online
// gateway payment (FEE-04).
var InternalMethods = []string{"cash", "card", "upi", "cheque", "bank_transfer", "online"}

// PostInternal is Post for receipts made by the system on someone's behalf (an accepted declaration, a gateway
// payment), which may use InternalMethods.
func (s Service) PostInternal(ctx context.Context, a audit.Actor, key string, in PostInput) (Receipt, bool, error) {
	return s.post(ctx, a, key, in, InternalMethods)
}

func (s Service) post(ctx context.Context, a audit.Actor, key string, in PostInput, methods []string) (Receipt, bool, error) {
	key = strings.TrimSpace(key)
	if len(key) < 8 || len(key) > 128 {
		return Receipt{}, false, crud.FieldErrors{{Field: "Idempotency-Key", Code: "invalid", Message: "Send an Idempotency-Key header of 8 to 128 characters."}}
	}
	if _, limited := scope.ClassSections(ctx); limited {
		return Receipt{}, false, ErrNotFound
	}
	in, err := normalisePost(in, Today(time.Now()), methods)
	if err != nil {
		return Receipt{}, false, err
	}
	hash := hashOf(in)
	var id string
	replayed := false
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, replayed, err = postTx(ctx, tx, a, key, in, hash)
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "fee_receipts_key_uq" {
		// a concurrent post with the same key won: answer with its receipt
		return s.replay(ctx, key, hash)
	}
	if err != nil {
		return Receipt{}, false, err
	}
	r, err := s.Receipt(ctx, id)
	return r, replayed, err
}

// postTx posts one receipt inside tx with the student locked. It returns the receipt id and whether the key was seen.
func postTx(ctx context.Context, tx pgx.Tx, a audit.Actor, key string, in PostInput, hash string) (id string, replayed bool, err error) {
	err = func() error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM students WHERE id::text = $1 FOR UPDATE`, in.StudentID); err != nil {
			return err
		}
		var oldHash string
		err := tx.QueryRow(ctx, `SELECT id::text, request_hash FROM fee_receipts WHERE idempotency_key = $1`, key).Scan(&id, &oldHash)
		if err == nil {
			if oldHash != hash {
				return ErrKeyReused
			}
			replayed = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sc, err := loadSchedule(ctx, tx, in.ScheduleID)
		if err != nil {
			return err
		}
		if sc.status != "active" {
			return crud.FieldErrors{{Field: "scheduleId", Code: "inactive", Message: "This fee schedule is inactive."}}
		}
		d, err := compute(ctx, tx, sc, in.StudentID, in.PaidOn)
		if err != nil {
			return err
		}
		if d.TotalDue == 0 {
			return crud.FieldErrors{{Field: "amount", Code: "nothing_due", Message: "Nothing is due for this schedule."}}
		}
		if in.Amount > d.TotalDue {
			return crud.FieldErrors{{Field: "amount", Code: "more_than_due", Message: "This is more than is due (" + rupees(d.TotalDue) + ")."}}
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if err := tx.QueryRow(ctx, `INSERT INTO fee_receipts (tenant_id, year_id, schedule_id, student_id, receipt_no, method, reference, paid_on, amount, note, collected_by, idempotency_key, request_hash)
				VALUES ($1, $2::uuid, $3::uuid, $4::uuid, '', $5, $6, $7::date, $8, $9, $10::uuid, $11, $12) RETURNING id::text`,
			tn.ID, sc.yearID, sc.id, in.StudentID, in.Method, in.Reference, in.PaidOn, in.Amount, in.Note, a.UserID, key, hash).Scan(&id); err != nil {
			return err
		}
		for _, p := range allocate(d, in.Amount) {
			var ft, rule *string
			if p.kind == "fee" {
				ft = &p.feeTypeID
			} else {
				rule = &p.ruleID
			}
			if _, err := tx.Exec(ctx, `INSERT INTO fee_receipt_lines (tenant_id, receipt_id, kind, fee_type_id, late_fee_rule_id, amount) VALUES ($1, $2::uuid, $3, $4::uuid, $5::uuid, $6)`,
				tn.ID, id, p.kind, ft, rule, p.amount); err != nil {
				return err
			}
		}
		var number string
		if err := tx.QueryRow(ctx, `SELECT receipt_no FROM fee_receipts WHERE id::text = $1`, id).Scan(&number); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "fee_receipts.create", ResourceType: "fee_receipt", ResourceID: id,
			After: map[string]any{"number": number, "studentId": in.StudentID, "scheduleId": in.ScheduleID, "amount": in.Amount, "method": in.Method, "paidOn": in.PaidOn}})
	}()
	return id, replayed, err
}

// PostInTx posts a receipt inside a transaction the caller already holds (an approval's decision), with the internal
// methods. The key makes it safe to run again. It returns the receipt id and number.
func (s Service) PostInTx(ctx context.Context, tx pgx.Tx, a audit.Actor, key string, in PostInput) (string, string, error) {
	in, err := normalisePost(in, Today(time.Now()), InternalMethods)
	if err != nil {
		return "", "", err
	}
	id, _, err := postTx(ctx, tx, a, key, in, hashOf(in))
	if err != nil {
		return "", "", err
	}
	var number string
	err = tx.QueryRow(ctx, `SELECT receipt_no FROM fee_receipts WHERE id::text = $1`, id).Scan(&number)
	return id, number, err
}

func (s Service) replay(ctx context.Context, key, hash string) (Receipt, bool, error) {
	var id, old string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, request_hash FROM fee_receipts WHERE idempotency_key = $1`, key).Scan(&id, &old)
	})
	if err != nil {
		return Receipt{}, false, err
	}
	if old != hash {
		return Receipt{}, false, ErrKeyReused
	}
	r, err := s.Receipt(ctx, id)
	return r, true, err
}

func rupees(paise int) string {
	b, _ := json.Marshal(float64(paise) / 100)
	return "₹" + string(b)
}

// Receipt returns one posted receipt.
func (s Service) Receipt(ctx context.Context, id string) (Receipt, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Receipt{}, ErrNotFound
	}
	var r Receipt
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = loadReceipt(ctx, tx, id)
		return err
	})
	return r, err
}

func loadReceipt(ctx context.Context, tx pgx.Tx, id string) (Receipt, error) {
	var r Receipt
	err := tx.QueryRow(ctx, `SELECT r.id::text, r.receipt_no, r.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')), st.registration_code,
			COALESCE((SELECT c.name FROM student_enrollments e JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id WHERE e.tenant_id = r.tenant_id AND e.student_id = r.student_id AND e.year_id = r.year_id AND e.deleted_at IS NULL LIMIT 1), ''),
			COALESCE((SELECT sc.name FROM student_enrollments e JOIN sections sc ON sc.tenant_id = e.tenant_id AND sc.id = e.section_id WHERE e.tenant_id = r.tenant_id AND e.student_id = r.student_id AND e.year_id = r.year_id AND e.deleted_at IS NULL LIMIT 1), ''),
			r.schedule_id::text, fs.name, y.name, r.method, r.paid_on::text, r.reference, r.note, u.display_name, r.amount, r.created_at,
			(SELECT name FROM tenants WHERE id = app_current_tenant())
		FROM fee_receipts r
		JOIN students st ON st.tenant_id = r.tenant_id AND st.id = r.student_id
		JOIN fee_schedules fs ON fs.tenant_id = r.tenant_id AND fs.id = r.schedule_id
		JOIN academic_years y ON y.tenant_id = r.tenant_id AND y.id = r.year_id
		LEFT JOIN users u ON u.tenant_id = r.tenant_id AND u.id = r.collected_by
		WHERE r.id::text = $1`, id).Scan(&r.ID, &r.Number, &r.StudentID, &r.StudentName, &r.RegistrationCode, &r.ClassName, &r.SectionName,
		&r.ScheduleID, &r.ScheduleName, &r.YearName, &r.Method, &r.PaidOn, &r.Reference, &r.Note, &r.CollectedBy, &r.Amount, &r.CreatedAt, &r.SchoolName)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	rows, err := tx.Query(ctx, `SELECT l.kind, COALESCE(ft.name, 'Late fee (' || lr.code || ')'), l.amount FROM fee_receipt_lines l
		LEFT JOIN fee_types ft ON ft.tenant_id = l.tenant_id AND ft.id = l.fee_type_id
		LEFT JOIN late_fee_rules lr ON lr.tenant_id = l.tenant_id AND lr.id = l.late_fee_rule_id
		WHERE l.receipt_id::text = $1 ORDER BY l.kind DESC, 2`, id)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var l ReceiptLine
		if err := rows.Scan(&l.Kind, &l.Label, &l.Amount); err != nil {
			return r, err
		}
		r.Lines = append(r.Lines, l)
	}
	return r, rows.Err()
}
