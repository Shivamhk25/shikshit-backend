package feecollection

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Fee insights (FEE-07): totals for an academic year, from the same ledger as the register (ledger.go), so a class's
// figures equal the sum of its register rows. Collected is what the fee heads were paid (cancelled payments left out);
// penalty is late fees paid; refunded is money given back by refunds. Efficiency is collected / net in basis points.
// Worked out on each request (no cache yet). Tenant-wide grants only.

// Figures are the money totals of one slice, in paise.
type Figures struct{ Billed, Concession, Net, Collected, Outstanding int }

// Slice is the figures of one class or one schedule.
type Slice struct {
	ID, Name string
	DueDate  *string // schedules only
	Figures
}

// Dashboard is the year's fee position.
type Dashboard struct {
	YearID, YearName string
	Figures
	Penalty, Refunded, EfficiencyBp int
	ByClass, BySchedule             []Slice
}

// Month is the money taken and given back in one month (YYYY-MM).
type Month struct {
	Month               string
	Collected, Refunded int
}

func efficiency(f Figures) int {
	if f.Net == 0 {
		return 0
	}
	return int(int64(f.Collected) * 10000 / int64(f.Net))
}

// resolveYear returns the given year, or the current one when yearID is empty.
func resolveYear(ctx context.Context, tx pgx.Tx, yearID string) (string, string, error) {
	var id, name string
	err := tx.QueryRow(ctx, `SELECT id::text, name FROM academic_years WHERE deleted_at IS NULL AND (($1 <> '' AND id::text = $1) OR ($1 = '' AND is_current))`, yearID).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		if yearID == "" {
			return "", "", crud.FieldErrors{{Field: "yearId", Code: "required", Message: "No academic year is current. Choose one."}}
		}
		return "", "", crud.FieldErrors{{Field: "yearId", Code: "not_found", Message: "This academic year does not exist."}}
	}
	return id, name, err
}

const sliceSums = `COALESCE(sum(gross), 0), COALESCE(sum(concession), 0), COALESCE(sum(gross - concession), 0), COALESCE(sum(paid), 0), COALESCE(sum(GREATEST(gross - concession - paid, 0)), 0)`

// FeeDashboard returns the fee position of a year (the current one when yearID is empty), optionally for one class.
func (s Service) FeeDashboard(ctx context.Context, yearID, classID string) (Dashboard, error) {
	d := Dashboard{ByClass: []Slice{}, BySchedule: []Slice{}}
	if _, limited := scope.ClassSections(ctx); limited {
		return d, ErrNotFound
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if d.YearID, d.YearName, err = resolveYear(ctx, tx, yearID); err != nil {
			return err
		}
		args := []any{d.YearID, "", classID, ""}
		f := &d.Figures
		if err := tx.QueryRow(ctx, `WITH `+ledgerCTE+` SELECT `+sliceSums+` FROM ledger`, args...).Scan(&f.Billed, &f.Concession, &f.Net, &f.Collected, &f.Outstanding); err != nil {
			return err
		}
		d.EfficiencyBp = efficiency(d.Figures)
		rows, err := tx.Query(ctx, `WITH `+ledgerCTE+` SELECT c.id::text, c.name, NULL::text, `+sliceSums+` FROM ledger JOIN classes c ON c.id = ledger.class_id
			GROUP BY c.id, c.name, c.display_order ORDER BY c.display_order, c.name`, args...)
		if err != nil {
			return err
		}
		if d.ByClass, err = scanSlices(rows); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `WITH `+ledgerCTE+` SELECT s.id::text, s.name, s.due_date::text, `+sliceSums+` FROM ledger JOIN fee_schedules s ON s.id = ledger.schedule_id
			GROUP BY s.id, s.name, s.due_date ORDER BY s.due_date, s.name`, args...)
		if err != nil {
			return err
		}
		if d.BySchedule, err = scanSlices(rows); err != nil {
			return err
		}
		// late fees paid and refunds given, on this year's receipts (of the class when asked)
		return tx.QueryRow(ctx, `SELECT
			COALESCE((SELECT sum(l.amount) FROM fee_receipt_lines l JOIN fee_receipts r ON r.tenant_id = l.tenant_id AND r.id = l.receipt_id
				WHERE r.year_id::text = $1 AND l.kind = 'late_fee' AND `+receiptInClass+`
				AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation')), 0),
			COALESCE((SELECT sum(f.amount) FROM fee_refunds f JOIN fee_receipts r ON r.tenant_id = f.tenant_id AND r.id = f.receipt_id
				WHERE f.year_id::text = $1 AND f.kind = 'refund' AND `+receiptInClass+`), 0)`, d.YearID, classID).Scan(&d.Penalty, &d.Refunded)
	})
	return d, err
}

// receiptInClass limits receipts r to students enrolled in class $2 that year, when $2 is not empty.
const receiptInClass = `($2 = '' OR EXISTS (SELECT 1 FROM student_enrollments e WHERE e.tenant_id = r.tenant_id AND e.student_id = r.student_id
	AND e.year_id = r.year_id AND e.class_id::text = $2 AND e.deleted_at IS NULL))`

func scanSlices(rows pgx.Rows) ([]Slice, error) {
	defer rows.Close()
	out := []Slice{}
	for rows.Next() {
		var x Slice
		if err := rows.Scan(&x.ID, &x.Name, &x.DueDate, &x.Billed, &x.Concession, &x.Net, &x.Collected, &x.Outstanding); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// FeeTrend returns, month by month, what payments took (fee heads and late fees, cancelled payments left out) and what
// refunds gave back, for a year (the current one when yearID is empty), optionally for one class.
func (s Service) FeeTrend(ctx context.Context, yearID, classID string) (string, string, []Month, error) {
	out := []Month{}
	if _, limited := scope.ClassSections(ctx); limited {
		return "", "", out, ErrNotFound
	}
	var id, name string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if id, name, err = resolveYear(ctx, tx, yearID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH m AS (
				SELECT to_char(r.paid_on, 'YYYY-MM') AS month, r.amount AS collected, 0::bigint AS refunded FROM fee_receipts r
				WHERE r.year_id::text = $1 AND `+receiptInClass+`
				AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation')
				UNION ALL
				SELECT to_char(f.refunded_on, 'YYYY-MM'), 0, f.amount FROM fee_refunds f JOIN fee_receipts r ON r.tenant_id = f.tenant_id AND r.id = f.receipt_id
				WHERE f.year_id::text = $1 AND f.kind = 'refund' AND `+receiptInClass+`
			)
			SELECT month, sum(collected), sum(refunded) FROM m GROUP BY month ORDER BY month`, id, classID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Month
			if err := rows.Scan(&x.Month, &x.Collected, &x.Refunded); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return id, name, out, err
}
