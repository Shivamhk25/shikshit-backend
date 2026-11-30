package selfservice

import (
	"context"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Day is the child's mark on one register day.
type Day struct {
	Date                        time.Time
	StatusName, Category, Color string
	ShortName, Note             *string
	EarlyCheckout               bool
	// Leave is "approved" when an approved leave request (SLF-08) covers the day, else "pending" when a pending one
	// does, else nil. It never changes the mark (founder A-38).
	Leave *string
}

// Absence is an absence report (ATT-04) as a parent sees it.
type Absence struct {
	Code, Reason, Stage       string
	FirstDayAway, LastDayAway time.Time
}

// Summary counts the days of the month by category; Marked is the number of days.
type Summary struct{ Marked, Present, Absent, Late, Excused, HalfDay, Holiday int }

// Calendar is one month of a child's attendance (SLF-03).
type Calendar struct {
	StudentID, Month string
	Days             []Day
	Absences         []Absence
	Summary          Summary
}

var monthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

// ParseMonth turns "YYYY-MM" into the first and last day of that month.
func ParseMonth(month string) (first, last time.Time, err error) {
	bad := crud.FieldErrors{{Field: "month", Code: "invalid", Message: "Give the month as YYYY-MM."}}
	if !monthPattern.MatchString(month) {
		return first, last, bad
	}
	first, perr := time.Parse("2006-01", month)
	if perr != nil || first.Year() < 1 {
		return first, last, bad
	}
	return first, first.AddDate(0, 1, -1), nil
}

// AttendanceCalendar returns one month ("YYYY-MM") of a child's attendance and records the read. A bad month is a
// crud.FieldErrors.
func (s Service) AttendanceCalendar(ctx context.Context, a audit.Actor, userID, studentID, month string) (Calendar, error) {
	c := Calendar{Month: month, Days: []Day{}, Absences: []Absence{}}
	first, last, err := ParseMonth(month)
	if err != nil {
		return c, err
	}
	uid, sid, ok := ids(userID, studentID)
	if !ok {
		return c, ErrNotFound
	}
	c.StudentID = sid
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := child(ctx, tx, uid, sid, []string{"stu", "att"})
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		// one mark per day: when the child is on two registers that day (moved section), the latest-updated mark wins
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (r.attendance_date) r.attendance_date, st.name, st.short_name, st.category, st.color, e.early_checkout, e.note
			FROM attendance_entries e
			JOIN attendance_registers r ON r.tenant_id = e.tenant_id AND r.id = e.register_id AND r.deleted_at IS NULL
			JOIN attendance_statuses st ON st.tenant_id = e.tenant_id AND st.id = e.status_id
			WHERE e.student_id = $1::uuid AND r.attendance_date BETWEEN $2::date AND $3::date
			ORDER BY r.attendance_date, e.updated_at DESC, e.id DESC`, sid, first, last)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d Day
			if err := rows.Scan(&d.Date, &d.StatusName, &d.ShortName, &d.Category, &d.Color, &d.EarlyCheckout, &d.Note); err != nil {
				rows.Close()
				return err
			}
			c.Days = append(c.Days, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := leaveDays(ctx, tx, sid, c.Days); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT code, reason, first_day_away, last_day_away, stage FROM student_absence_reports
			WHERE student_id = $1::uuid AND deleted_at IS NULL AND first_day_away <= $3::date AND last_day_away >= $2::date
			ORDER BY first_day_away, code`, sid, first, last)
		if err != nil {
			return err
		}
		for rows.Next() {
			var ab Absence
			if err := rows.Scan(&ab.Code, &ab.Reason, &ab.FirstDayAway, &ab.LastDayAway, &ab.Stage); err != nil {
				rows.Close()
				return err
			}
			c.Absences = append(c.Absences, ab)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.attendance_calendar.read", ResourceType: "student", ResourceID: sid,
			After: map[string]any{"month": month}})
	})
	if err != nil {
		return c, err
	}
	c.Summary = summarise(c.Days)
	return c, nil
}

// leaveDays sets Leave on the days a pending or approved leave request of the student covers; approved wins.
func leaveDays(ctx context.Context, tx pgx.Tx, studentID string, days []Day) error {
	if len(days) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT first_day_away, last_day_away, status FROM student_leave_requests
		WHERE student_id = $1::uuid AND deleted_at IS NULL AND status IN ('pending', 'approved')
		AND first_day_away <= $3::date AND last_day_away >= $2::date`, studentID, days[0].Date, days[len(days)-1].Date)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var first, last time.Time
		var status string
		if err := rows.Scan(&first, &last, &status); err != nil {
			return err
		}
		for i := range days {
			d := &days[i]
			if d.Date.Before(first) || d.Date.After(last) || (d.Leave != nil && *d.Leave == "approved") {
				continue
			}
			v := status
			d.Leave = &v
		}
	}
	return rows.Err()
}

func summarise(days []Day) Summary {
	s := Summary{Marked: len(days)}
	for _, d := range days {
		switch d.Category {
		case "present":
			s.Present++
		case "absent":
			s.Absent++
		case "late":
			s.Late++
		case "excused":
			s.Excused++
		case "half_day":
			s.HalfDay++
		case "holiday":
			s.Holiday++
		}
	}
	return s
}
