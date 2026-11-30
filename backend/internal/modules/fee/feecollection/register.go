package feecollection

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Fee collection register (FEE-17): for one fee schedule, every enrolled student with what they were billed, given
// off, paid and still owe (the ledger, ledger.go). Read-only: it is worked out, not typed in. Due includes late fees
// accrued on AsOf (default today) and not yet paid, so it equals the counter's due that day. Tenant-wide grants only,
// like the counter.

// RegisterRow is one student of the register. Status is paid (nothing owed), partial or unpaid.
type RegisterRow struct {
	StudentID, StudentName, RegistrationCode, ClassName, SectionName, Status string
	RollNumber                                                               *string
	Billed, Concession, Net, Paid, LateFee, Due                              int
}

// RegisterTotals sums every matching row, not only the page.
type RegisterTotals struct{ Students, Billed, Concession, Net, Paid, LateFee, Due int }

// RegisterPage is one page of the register.
type RegisterPage struct {
	crud.Page[RegisterRow]
	Totals                          RegisterTotals
	ScheduleName, DueDate, YearName string
}

// RegisterFilter narrows the register. ScheduleID is required; Status is paid, partial or unpaid; AsOf (YYYY-MM-DD,
// default today) is the day late fees are worked out for.
type RegisterFilter struct{ ScheduleID, ClassID, SectionID, Status, AsOf string }

// RegisterSortKeys are the sort keys clients may use.
var RegisterSortKeys = crud.Sorts{"studentName": "student_name", "className": "class_order", "due": "due", "paid": "paid", "billed": "billed"}

// RegisterDefaultSort lists by class, then student.
const RegisterDefaultSort = "className,studentName"

var registerRows = lateCTE(7) + `, fees AS (
	SELECT student_id, class_id, section_id, sum(gross) AS billed, sum(concession) AS concession, sum(gross - concession) AS net, sum(paid) AS paid,
		sum(GREATEST(gross - concession - paid, 0)) AS fee_due
	FROM ledger GROUP BY student_id, class_id, section_id
), per AS (
	SELECT fees.*, COALESCE(lt.late_fee, 0) AS late_fee, fees.fee_due + COALESCE(lt.late_fee, 0) AS due
	FROM fees LEFT JOIN (SELECT student_id, sum(late_due) AS late_fee FROM late GROUP BY student_id) lt ON lt.student_id = fees.student_id
), reg AS (
	SELECT per.*, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) AS student_name, st.registration_code,
		c.name AS class_name, c.display_order AS class_order, sc.name AS section_name,
		(SELECT e.roll_number FROM student_enrollments e WHERE e.tenant_id = st.tenant_id AND e.student_id = st.id AND e.year_id::text = $1 AND e.deleted_at IS NULL LIMIT 1) AS roll_number,
		CASE WHEN per.due = 0 THEN 'paid' WHEN per.paid = 0 THEN 'unpaid' ELSE 'partial' END AS status
	FROM per JOIN students st ON st.id = per.student_id JOIN classes c ON c.id = per.class_id JOIN sections sc ON sc.id = per.section_id
)
SELECT `

const registerWhere = ` FROM reg WHERE ($5 = '' OR status = $5) AND ($6 = '' OR student_name ILIKE $6 ESCAPE '\' OR registration_code ILIKE $6 ESCAPE '\')`

// Register returns one page of the register for a schedule.
func (s Service) Register(ctx context.Context, q crud.ListQuery, f RegisterFilter) (RegisterPage, error) {
	out := RegisterPage{Page: crud.Page[RegisterRow]{Items: []RegisterRow{}, Page: q.Page, Size: q.Size}}
	if _, limited := scope.ClassSections(ctx); limited {
		return out, ErrNotFound
	}
	var errs crud.FieldErrors
	if f.ScheduleID == "" {
		errs.Add("scheduleId", "required", "Choose a fee schedule.")
	}
	if f.Status != "" {
		errs.Choice("status", f.Status, "paid", "partial", "unpaid")
	}
	asOf, err := dayOr(f.AsOf)
	if err != nil {
		errs.Add("asOf", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	if err := errs.OrNil(); err != nil {
		return out, err
	}
	search := ""
	if q.Search != "" {
		search = crud.LikePattern(q.Search)
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var yearID string
		err := tx.QueryRow(ctx, `SELECT s.year_id::text, s.name, s.due_date::text, y.name FROM fee_schedules s JOIN academic_years y ON y.tenant_id = s.tenant_id AND y.id = s.year_id
			WHERE s.id::text = $1 AND s.deleted_at IS NULL`, f.ScheduleID).Scan(&yearID, &out.ScheduleName, &out.DueDate, &out.YearName)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "scheduleId", Code: "not_found", Message: "This fee schedule does not exist."}}
		}
		if err != nil {
			return err
		}
		args := []any{yearID, f.ScheduleID, f.ClassID, f.SectionID, f.Status, search, asOf}
		t := &out.Totals
		if err := tx.QueryRow(ctx, `WITH `+ledgerCTE+registerRows+`count(*), COALESCE(sum(billed), 0), COALESCE(sum(concession), 0), COALESCE(sum(net), 0), COALESCE(sum(paid), 0), COALESCE(sum(late_fee), 0), COALESCE(sum(due), 0)`+registerWhere, args...).
			Scan(&t.Students, &t.Billed, &t.Concession, &t.Net, &t.Paid, &t.LateFee, &t.Due); err != nil {
			return err
		}
		out.Total = t.Students
		order := q.OrderBy
		if order == "" {
			order = "class_order, class_name, section_name, student_name"
		}
		rows, err := tx.Query(ctx, `WITH `+ledgerCTE+registerRows+`student_id::text, student_name, registration_code, class_name, section_name, status, roll_number,
			billed, concession, net, paid, late_fee, due`+registerWhere+` ORDER BY `+order+`, student_id LIMIT `+strconv.Itoa(q.Size)+` OFFSET `+strconv.Itoa(q.Offset()), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r RegisterRow
			if err := rows.Scan(&r.StudentID, &r.StudentName, &r.RegistrationCode, &r.ClassName, &r.SectionName, &r.Status, &r.RollNumber,
				&r.Billed, &r.Concession, &r.Net, &r.Paid, &r.LateFee, &r.Due); err != nil {
				return err
			}
			out.Items = append(out.Items, r)
		}
		return rows.Err()
	})
	return out, err
}
