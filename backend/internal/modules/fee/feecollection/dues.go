// Package feecollection implements FEE-01 Fee Collection (first slice): what a student owes for a fee schedule, and
// posting a counter payment that is split across late fees and fee heads, numbered and kept append-only.
//
// How a due is worked out, for a student and a schedule:
//   - each fee type in the schedule is billed once, at the amount of the student's class that year (FEE-11); a fee type
//     with no amount for the class is not billed. "new_students" types are billed only to students admitted on or
//     after the year began, "existing_students" ones to the others, and "optional" ones only to students with an active election for the
//     schedule's year (FEE-05);
//   - the student's active concessions (FEE-03) in force on the due date reduce it: fixed ones by their paise,
//     percentages by that share of the amount (rounded down), never below zero;
//   - what earlier receipts paid for that fee type is taken off, except receipts that were cancelled (FEE-16);
//   - an active late fee rule (FEE-14) on any of those fee types applies when the payment day is more than its days
//     after the due date and something it covers is still unpaid: a fixed amount, or its percentage of the billed (net)
//     amount of the fee types it covers, capped; charged once per schedule (what was paid of it is taken off).
package feecollection

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the schedule, student or receipt does not exist.
var ErrNotFound = resource.ErrNotFound

// Line is one fee head of a due.
type Line struct {
	FeeTypeID, Code, Name, CategoryName string
	Gross, Concession, Net, Paid, Due   int
}

// LateFee is one late fee rule that applies.
type LateFee struct {
	RuleID, Code      string
	Amount, Paid, Due int
}

// Dues is what a student owes for one schedule on one day.
type Dues struct {
	StudentID, StudentName, RegistrationCode, ClassName, SectionName string
	ScheduleID, ScheduleName, DueDate, YearID, PaidOn                string
	Lines                                                            []Line
	LateFees                                                         []LateFee
	TotalDue                                                         int
}

type schedule struct{ id, yearID, name, dueDate, status, yearStart string }

func loadSchedule(ctx context.Context, tx pgx.Tx, id string) (schedule, error) {
	var s schedule
	err := tx.QueryRow(ctx, `SELECT fs.id::text, fs.year_id::text, fs.name, fs.due_date::text, fs.status, y.start_date::text
		FROM fee_schedules fs JOIN academic_years y ON y.tenant_id = fs.tenant_id AND y.id = fs.year_id
		WHERE fs.id::text = $1 AND fs.deleted_at IS NULL`, id).Scan(&s.id, &s.yearID, &s.name, &s.dueDate, &s.status, &s.yearStart)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, crud.FieldErrors{{Field: "scheduleId", Code: "not_found", Message: "This fee schedule does not exist."}}
	}
	return s, err
}

// compute works out the dues of one student for one schedule as of paidOn, inside tx.
func compute(ctx context.Context, tx pgx.Tx, s schedule, studentID, paidOn string) (Dues, error) {
	d := Dues{StudentID: studentID, ScheduleID: s.id, ScheduleName: s.name, DueDate: s.dueDate, YearID: s.yearID, PaidOn: paidOn, Lines: []Line{}, LateFees: []LateFee{}}
	var classID string
	var admitted *string
	err := tx.QueryRow(ctx, `SELECT btrim(st.first_name || ' ' || COALESCE(st.last_name, '')), st.registration_code, st.admission_date::text,
			e.class_id::text, c.name, sc.name
		FROM students st
		JOIN student_enrollments e ON e.tenant_id = st.tenant_id AND e.student_id = st.id AND e.year_id::text = $2 AND e.status = 'enrolled' AND e.deleted_at IS NULL
		JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
		JOIN sections sc ON sc.tenant_id = e.tenant_id AND sc.id = e.section_id
		WHERE st.id::text = $1 AND st.deleted_at IS NULL`, studentID, s.yearID).Scan(&d.StudentName, &d.RegistrationCode, &admitted, &classID, &d.ClassName, &d.SectionName)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, crud.FieldErrors{{Field: "studentId", Code: "not_enrolled", Message: "This student is not enrolled in a class for the schedule's academic year."}}
	}
	if err != nil {
		return d, err
	}
	isNew := admitted != nil && *admitted >= s.yearStart
	rows, err := tx.Query(ctx, `SELECT ft.id::text, ft.code, ft.name, c.name, ft.applicability, fs.amount,
			COALESCE((SELECT sum(l.amount) FROM fee_receipt_lines l JOIN fee_receipts r ON r.tenant_id = l.tenant_id AND r.id = l.receipt_id
				WHERE r.student_id::text = $3 AND r.schedule_id = x.schedule_id AND l.kind = 'fee' AND l.fee_type_id = ft.id
				AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = r.tenant_id AND f.receipt_id = r.id AND f.kind = 'cancellation' AND f.status = 'approved')), 0),
			EXISTS (SELECT 1 FROM student_fee_elections el WHERE el.tenant_id = ft.tenant_id AND el.student_id::text = $3 AND el.fee_type_id = ft.id
				AND el.year_id::text = $2 AND (el.schedule_id IS NULL OR el.schedule_id = x.schedule_id) AND el.status = 'active' AND el.deleted_at IS NULL)
		FROM fee_schedule_fee_types x
		JOIN fee_types ft ON ft.tenant_id = x.tenant_id AND ft.id = x.fee_type_id AND ft.deleted_at IS NULL
		JOIN fee_categories c ON c.tenant_id = ft.tenant_id AND c.id = ft.category_id
		JOIN fee_structures fs ON fs.tenant_id = ft.tenant_id AND fs.fee_type_id = ft.id AND fs.year_id::text = $2 AND fs.class_id::text = $4
		WHERE x.schedule_id::text = $1
		ORDER BY c.name, ft.name, ft.id`, s.id, s.yearID, studentID, classID)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var l Line
		var appl string
		var elected bool
		if err := rows.Scan(&l.FeeTypeID, &l.Code, &l.Name, &l.CategoryName, &appl, &l.Gross, &l.Paid, &elected); err != nil {
			rows.Close()
			return d, err
		}
		if appl == "optional" && !elected || appl == "new_students" && !isNew || appl == "existing_students" && isNew {
			continue
		}
		d.Lines = append(d.Lines, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return d, err
	}
	// concessions in force on the due date
	crows, err := tx.Query(ctx, `SELECT x.fee_type_id::text, ct.value_type, sc.value
		FROM student_concessions sc
		JOIN concession_types ct ON ct.tenant_id = sc.tenant_id AND ct.id = sc.concession_type_id
		JOIN student_concession_fee_types x ON x.tenant_id = sc.tenant_id AND x.concession_id = sc.id
		WHERE sc.student_id::text = $1 AND sc.status = 'active' AND sc.deleted_at IS NULL
		AND sc.effective_from <= $2::date AND (sc.effective_until IS NULL OR sc.effective_until >= $2::date)`, studentID, s.dueDate)
	if err != nil {
		return d, err
	}
	off := map[string]int{}
	pct := map[string]int{}
	for crows.Next() {
		var ft, vt string
		var v int
		if err := crows.Scan(&ft, &vt, &v); err != nil {
			crows.Close()
			return d, err
		}
		if vt == "percentage" {
			pct[ft] += v
		} else {
			off[ft] += v
		}
	}
	crows.Close()
	byType := map[string]*Line{}
	for i := range d.Lines {
		l := &d.Lines[i]
		c := off[l.FeeTypeID] + int(int64(l.Gross)*int64(min(pct[l.FeeTypeID], 10000))/10000)
		l.Concession = min(c, l.Gross)
		l.Net = l.Gross - l.Concession
		l.Due = max(l.Net-l.Paid, 0)
		byType[l.FeeTypeID] = l
		d.TotalDue += l.Due
	}
	// late fees
	due, _ := time.Parse("2006-01-02", s.dueDate)
	lrows, err := tx.Query(ctx, `SELECT r.id::text, r.code, r.days_after_due, r.value_type, r.value, r.max_cap, array_agg(x.fee_type_id::text),
			COALESCE((SELECT sum(l.amount) FROM fee_receipt_lines l JOIN fee_receipts rc ON rc.tenant_id = l.tenant_id AND rc.id = l.receipt_id
				WHERE rc.student_id::text = $2 AND rc.schedule_id::text = $1 AND l.kind = 'late_fee' AND l.late_fee_rule_id = r.id
				AND NOT EXISTS (SELECT 1 FROM fee_refunds f WHERE f.tenant_id = rc.tenant_id AND f.receipt_id = rc.id AND f.kind = 'cancellation' AND f.status = 'approved')), 0)
		FROM late_fee_rules r JOIN late_fee_rule_fee_types x ON x.tenant_id = r.tenant_id AND x.rule_id = r.id
		WHERE r.status = 'active' AND r.deleted_at IS NULL
		AND x.fee_type_id IN (SELECT fee_type_id FROM fee_schedule_fee_types WHERE schedule_id::text = $1)
		GROUP BY r.id ORDER BY r.days_after_due, r.code`, s.id, studentID)
	if err != nil {
		return d, err
	}
	defer lrows.Close()
	for lrows.Next() {
		var lf LateFee
		var days, value int
		var vt string
		var maxCap *int
		var types []string
		if err := lrows.Scan(&lf.RuleID, &lf.Code, &days, &vt, &value, &maxCap, &types, &lf.Paid); err != nil {
			return d, err
		}
		base, outstanding := 0, 0
		for _, ft := range types {
			if l := byType[ft]; l != nil {
				base += l.Net
				outstanding += l.Due
			}
		}
		if base == 0 || !(paidOn > due.AddDate(0, 0, days).Format("2006-01-02")) || outstanding == 0 && lf.Paid == 0 {
			continue
		}
		lf.Amount = value
		if vt == "percentage" {
			lf.Amount = int(int64(base) * int64(value) / 10000)
		}
		if maxCap != nil && lf.Amount > *maxCap {
			lf.Amount = *maxCap
		}
		lf.Due = max(lf.Amount-lf.Paid, 0)
		if lf.Amount == 0 {
			continue
		}
		d.LateFees = append(d.LateFees, lf)
		d.TotalDue += lf.Due
	}
	return d, lrows.Err()
}

// Today is the date in India.
func Today(now time.Time) string {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		loc = time.FixedZone("IST", 5*3600+1800)
	}
	return now.In(loc).Format("2006-01-02")
}

func dayOr(v string) (string, error) {
	if v == "" {
		return Today(time.Now()), nil
	}
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return "", crud.FieldErrors{{Field: "paidOn", Code: "invalid_date", Message: "Enter the date as YYYY-MM-DD."}}
	}
	return v, nil
}

// Service reads dues and posts payments.
type Service struct {
	DB tenancy.Beginner
	// Approvals files the approval request of every refund and cancellation; its registry must hold RegisterRefunds.
	Approvals approvals.Service
}

// Dues returns what a student owes for a schedule as of paidOn (today in India when empty).
func (s Service) Dues(ctx context.Context, scheduleID, studentID, paidOn string) (Dues, error) {
	on, err := dayOr(paidOn)
	if err != nil {
		return Dues{}, err
	}
	if _, limited := scope.ClassSections(ctx); limited {
		return Dues{}, ErrNotFound // fee collection is for school-wide grants only
	}
	var out Dues
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		sc, err := loadSchedule(ctx, tx, scheduleID)
		if err != nil {
			return err
		}
		out, err = compute(ctx, tx, sc, studentID, on)
		return err
	})
	return out, err
}

// RosterStudent is one student of a section with what they owe.
type RosterStudent struct {
	StudentID, Name, RegistrationCode string
	RollNumber                        *string
	TotalDue, Paid                    int
}

// Roster lists the students of a class section for a schedule with what each owes as of paidOn.
func (s Service) Roster(ctx context.Context, scheduleID, classID, sectionID, paidOn string) ([]RosterStudent, error) {
	on, err := dayOr(paidOn)
	if err != nil {
		return nil, err
	}
	if _, limited := scope.ClassSections(ctx); limited {
		return nil, ErrNotFound // fee collection is for school-wide grants only
	}
	out := []RosterStudent{}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		sc, err := loadSchedule(ctx, tx, scheduleID)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT e.student_id::text, e.roll_number FROM student_enrollments e
			JOIN students st ON st.tenant_id = e.tenant_id AND st.id = e.student_id AND st.deleted_at IS NULL
			WHERE e.year_id::text = $1 AND e.class_id::text = $2 AND e.section_id::text = $3 AND e.status = 'enrolled' AND e.deleted_at IS NULL
			ORDER BY NULLIF(regexp_replace(e.roll_number, '\D', '', 'g'), '')::numeric NULLS LAST, e.roll_number NULLS LAST, st.first_name, st.id`, sc.yearID, classID, sectionID)
		if err != nil {
			return err
		}
		type sr struct {
			id   string
			roll *string
		}
		var ids []sr
		for rows.Next() {
			var x sr
			if err := rows.Scan(&x.id, &x.roll); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, x)
		}
		rows.Close()
		for _, x := range ids {
			d, err := compute(ctx, tx, sc, x.id, on)
			if err != nil {
				return err
			}
			paid := 0
			for _, l := range d.Lines {
				paid += l.Paid
			}
			for _, l := range d.LateFees {
				paid += l.Paid
			}
			out = append(out, RosterStudent{StudentID: x.id, Name: d.StudentName, RegistrationCode: d.RegistrationCode, RollNumber: x.roll, TotalDue: d.TotalDue, Paid: paid})
		}
		return nil
	})
	return out, err
}

// allocate splits amount across the late fees first, then the fee heads in order. It returns the parts.
func allocate(d Dues, amount int) []part {
	var out []part
	left := amount
	for _, lf := range d.LateFees {
		if take := min(left, lf.Due); take > 0 {
			out = append(out, part{kind: "late_fee", ruleID: lf.RuleID, amount: take})
			left -= take
		}
	}
	for _, l := range d.Lines {
		if take := min(left, l.Due); take > 0 {
			out = append(out, part{kind: "fee", feeTypeID: l.FeeTypeID, amount: take})
			left -= take
		}
	}
	return out
}

type part struct {
	kind, feeTypeID, ruleID string
	amount                  int
}
