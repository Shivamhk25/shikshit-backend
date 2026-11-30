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
// Outstanding includes late fees accrued on the asOf day and not yet paid (LateFeeDue), as the register's due does.
// Worked out on each request (no cache yet). A tenant-wide grant sees the school; a class-section grant (a teacher)
// sees the students enrolled in those sections only.

// Figures are the money totals of one slice, in paise.
type Figures struct{ Billed, Concession, Net, Collected, LateFeeDue, Outstanding int }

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

// insightCTE is the ledger limited to the caller's sections ($6, $7) with the late fees accrued on $5. Parameters: $1 year,
// $2 ”, $3 class or ”, $4 ”, $5 asOf, $6 limited, $7 mapping ids.
var insightCTE = `WITH ` + ledgerInSections(6) + lateCTE(5)

// sectionArgs is the caller's class-section limit as query parameters: whether one applies, and the mapping ids.
func sectionArgs(ctx context.Context) (bool, []string) {
	ids, limited := scope.ClassSections(ctx)
	if ids == nil {
		ids = []string{}
	}
	return limited, ids
}

// FeeDashboard returns the fee position of a year (the current one when yearID is empty), optionally for one class, with
// late fees worked out for asOf (YYYY-MM-DD, default today).
func (s Service) FeeDashboard(ctx context.Context, yearID, classID, asOf string) (Dashboard, error) {
	d := Dashboard{ByClass: []Slice{}, BySchedule: []Slice{}}
	day, err := dayOr(asOf)
	if err != nil {
		return d, crud.FieldErrors{{Field: "asOf", Code: "invalid_date", Message: "Enter the date as YYYY-MM-DD."}}
	}
	limited, ids := sectionArgs(ctx)
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if d.YearID, d.YearName, err = resolveYear(ctx, tx, yearID); err != nil {
			return err
		}
		args := []any{d.YearID, "", classID, "", day, limited, ids}
		f := &d.Figures
		if err := tx.QueryRow(ctx, insightCTE+` SELECT `+sliceSums+`, (SELECT COALESCE(sum(late_due), 0) FROM late) FROM ledger`, args...).
			Scan(&f.Billed, &f.Concession, &f.Net, &f.Collected, &f.Outstanding, &f.LateFeeDue); err != nil {
			return err
		}
		f.Outstanding += f.LateFeeDue
		d.EfficiencyBp = efficiency(d.Figures)
		rows, err := tx.Query(ctx, insightCTE+` SELECT c.id::text, c.name, NULL::text, `+sliceSums+`,
			(SELECT COALESCE(sum(late_due), 0) FROM late WHERE late.class_id = c.id) FROM ledger JOIN classes c ON c.id = ledger.class_id
			GROUP BY c.id, c.name, c.display_order ORDER BY c.display_order, c.name`, args...)
		if err != nil {
			return err
		}
		if d.ByClass, err = scanSlices(rows); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, insightCTE+` SELECT s.id::text, s.name, s.due_date::text, `+sliceSums+`,
			(SELECT COALESCE(sum(late_due), 0) FROM late WHERE late.schedule_id = s.id) FROM ledger JOIN fee_schedules s ON s.id = ledger.schedule_id
			GROUP BY s.id, s.name, s.due_date ORDER BY s.due_date, s.name`, args...)
		if err != nil {
			return err
		}
		if d.BySchedule, err = scanSlices(rows); err != nil {
			return err
		}
		// late fees paid and refunds given, on this year's receipts (of the class when asked, of the caller's sections)
		return tx.QueryRow(ctx, `SELECT
			COALESCE((SELECT sum(l.amount) FROM fee_receipt_lines l JOIN fee_receipts r ON r.tenant_id = l.tenant_id AND r.id = l.receipt_id
				WHERE r.year_id::text = $1 AND l.kind = 'late_fee' AND `+receiptInClass+`
				AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation' AND f.status = 'approved')), 0),
			COALESCE((SELECT sum(f.amount) FROM fee_refunds f JOIN fee_receipts r ON r.tenant_id = f.tenant_id AND r.id = f.receipt_id
				WHERE f.year_id::text = $1 AND f.kind = 'refund' AND f.status = 'approved' AND `+receiptInClass+`), 0)`, d.YearID, classID, limited, ids).Scan(&d.Penalty, &d.Refunded)
	})
	return d, err
}

// receiptInClass limits receipts r to students enrolled in class $2 that year, when $2 is not empty, and, when $3 is
// true, to students enrolled in one of the class-section mappings $4.
const receiptInClass = `($2 = '' OR EXISTS (SELECT 1 FROM student_enrollments e WHERE e.tenant_id = r.tenant_id AND e.student_id = r.student_id
	AND e.year_id = r.year_id AND e.class_id::text = $2 AND e.deleted_at IS NULL))
	AND ($3::boolean = false OR EXISTS (SELECT 1 FROM student_enrollments e JOIN class_section_mappings m ON m.tenant_id = e.tenant_id
		AND m.year_id = e.year_id AND m.class_id = e.class_id AND m.section_id = e.section_id AND m.deleted_at IS NULL
		WHERE e.tenant_id = r.tenant_id AND e.student_id = r.student_id AND e.year_id = r.year_id AND e.deleted_at IS NULL AND m.id::text = ANY($4::text[])))`

func scanSlices(rows pgx.Rows) ([]Slice, error) {
	defer rows.Close()
	out := []Slice{}
	for rows.Next() {
		var x Slice
		if err := rows.Scan(&x.ID, &x.Name, &x.DueDate, &x.Billed, &x.Concession, &x.Net, &x.Collected, &x.Outstanding, &x.LateFeeDue); err != nil {
			return nil, err
		}
		x.Outstanding += x.LateFeeDue
		out = append(out, x)
	}
	return out, rows.Err()
}

// FeeTrend returns, month by month, what payments took (fee heads and late fees, cancelled payments left out) and what
// refunds gave back, for a year (the current one when yearID is empty), optionally for one class, within the caller's
// sections.
func (s Service) FeeTrend(ctx context.Context, yearID, classID string) (string, string, []Month, error) {
	out := []Month{}
	limited, ids := sectionArgs(ctx)
	var id, name string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if id, name, err = resolveYear(ctx, tx, yearID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH m AS (
				SELECT to_char(r.paid_on, 'YYYY-MM') AS month, r.amount AS collected, 0::bigint AS refunded FROM fee_receipts r
				WHERE r.year_id::text = $1 AND `+receiptInClass+`
				AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation' AND f.status = 'approved')
				UNION ALL
				SELECT to_char(f.refunded_on, 'YYYY-MM'), 0, f.amount FROM fee_refunds f JOIN fee_receipts r ON r.tenant_id = f.tenant_id AND r.id = f.receipt_id
				WHERE f.year_id::text = $1 AND f.kind = 'refund' AND f.status = 'approved' AND `+receiptInClass+`
			)
			SELECT month, sum(collected), sum(refunded) FROM m GROUP BY month ORDER BY month`, id, classID, limited, ids)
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
