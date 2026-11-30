package feecollection

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Payments (FEE-15): the receipts posted at the counter, as a list. Receipts are append-only, so the list is read-only;
// a receipt's detail and PDF come from Receipt. Like the counter, it is for tenant-wide grants only.

// Payment is one row of the payments list.
type Payment struct {
	ID, Number, StudentID, StudentName, RegistrationCode string
	ScheduleID, ScheduleName, YearID, YearName, Method   string
	PaidOn                                               string
	Reference, CollectedBy                               *string
	Status                                               string // paid or cancelled (FEE-16)
	Amount, Refunded                                     int    // Refunded: given back by refunds, not cancellations
	CreatedAt                                            time.Time
}

// PaymentFilter narrows the payments list. From and To bound the payment day (inclusive).
type PaymentFilter struct{ StudentID, ScheduleID, YearID, Method, From, To string }

// PaymentPage is one page of payments plus what every matching payment kept, in paise: cancelled payments count
// nothing and refunds are taken off.
type PaymentPage struct {
	crud.Page[Payment]
	TotalAmount int
}

const (
	cancelled = `EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation' AND f.status = 'approved')`
	refunded  = `COALESCE((SELECT sum(f.amount) FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'refund' AND f.status = 'approved'), 0)`
)

// PaymentSortKeys are the sort keys clients may use.
var PaymentSortKeys = crud.Sorts{"number": "r.receipt_no", "paidOn": "r.paid_on", "amount": "r.amount", "studentName": "student_name", "createdAt": "r.created_at"}

// PaymentDefaultSort lists the newest first.
const PaymentDefaultSort = "-createdAt"

// NormalisePaymentFilter validates the filter.
func NormalisePaymentFilter(f PaymentFilter) (PaymentFilter, error) {
	var errs crud.FieldErrors
	if f.Method != "" {
		errs.Choice("method", f.Method, Methods...)
	}
	for _, d := range []struct{ field, v string }{{"from", f.From}, {"to", f.To}} {
		if d.v == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", d.v); err != nil {
			errs.Add(d.field, "invalid_date", "Enter the date as YYYY-MM-DD.")
		}
	}
	if f.From != "" && f.To != "" && f.To < f.From {
		errs.Add("to", "before_start", "The end date cannot be before the start date.")
	}
	return f, errs.OrNil()
}

// Payments returns one page of posted receipts, newest first by default.
func (s Service) Payments(ctx context.Context, q crud.ListQuery, f PaymentFilter) (PaymentPage, error) {
	out := PaymentPage{Page: crud.Page[Payment]{Items: []Payment{}, Page: q.Page, Size: q.Size}}
	if _, limited := scope.ClassSections(ctx); limited {
		return out, nil
	}
	f, err := NormalisePaymentFilter(f)
	if err != nil {
		return out, err
	}
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	for _, c := range []struct{ cond, v string }{
		{"r.student_id::text = ?", f.StudentID}, {"r.schedule_id::text = ?", f.ScheduleID}, {"r.year_id::text = ?", f.YearID},
		{"r.method = ?", f.Method}, {"r.paid_on >= ?::date", f.From}, {"r.paid_on <= ?::date", f.To},
	} {
		if c.v != "" {
			add(c.cond, c.v)
		}
	}
	if q.Search != "" {
		add(`(r.receipt_no ILIKE ? ESCAPE '\' OR st.registration_code ILIKE $`+strconv.Itoa(len(args)+1)+` ESCAPE '\'
			OR (st.first_name || ' ' || COALESCE(st.last_name, '')) ILIKE $`+strconv.Itoa(len(args)+1)+` ESCAPE '\')`, crud.LikePattern(q.Search))
	}
	cond := "TRUE"
	if len(where) > 0 {
		cond = strings.Join(where, " AND ")
	}
	from := ` FROM fee_receipts r JOIN students st ON st.tenant_id = r.tenant_id AND st.id = r.student_id WHERE ` + cond
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(CASE WHEN `+cancelled+` THEN 0 ELSE r.amount - `+refunded+` END), 0)`+from, args...).Scan(&out.Total, &out.TotalAmount); err != nil {
			return err
		}
		order := q.OrderBy
		if order == "" {
			order = "r.created_at DESC"
		}
		rows, err := tx.Query(ctx, `SELECT r.id::text, r.receipt_no, r.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) AS student_name,
				st.registration_code, r.schedule_id::text, (SELECT fs.name FROM fee_schedules fs WHERE fs.tenant_id = r.tenant_id AND fs.id = r.schedule_id),
				r.year_id::text, (SELECT y.name FROM academic_years y WHERE y.tenant_id = r.tenant_id AND y.id = r.year_id), r.method, r.paid_on::text,
				r.reference, (SELECT u.display_name FROM users u WHERE u.tenant_id = r.tenant_id AND u.id = r.collected_by), r.amount, CASE WHEN `+cancelled+` THEN 'cancelled' ELSE 'paid' END, `+refunded+`, r.created_at`+
			from+` ORDER BY `+order+`, r.id LIMIT `+strconv.Itoa(q.Size)+` OFFSET `+strconv.Itoa(q.Offset()), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p Payment
			if err := rows.Scan(&p.ID, &p.Number, &p.StudentID, &p.StudentName, &p.RegistrationCode, &p.ScheduleID, &p.ScheduleName,
				&p.YearID, &p.YearName, &p.Method, &p.PaidOn, &p.Reference, &p.CollectedBy, &p.Amount, &p.Status, &p.Refunded, &p.CreatedAt); err != nil {
				return err
			}
			out.Items = append(out.Items, p)
		}
		return rows.Err()
	})
	return out, err
}
