package selfservice

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Student is the child a Today view is about (SLF-02).
type Student struct {
	ID, Name  string
	ClassName *string // class and section of the current year's live enrollment, else the latest; nil without one
}

// Event is a holiday or a calendar event on the school calendar.
type Event struct {
	Date        time.Time // the first day it covers from the day asked, so a running holiday shows as today
	Title, Kind string    // Kind is "holiday" or "event"
}

// TodayStudent returns the child the Today view is about and records the read (slf.today_view.read). The same child
// rule as the profile applies: any other student, a malformed id or the Students module off is ErrNotFound.
func (s Service) TodayStudent(ctx context.Context, a audit.Actor, userID, studentID string) (Student, error) {
	var st Student
	uid, sid, ok := ids(userID, studentID)
	if !ok {
		return st, ErrNotFound
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := child(ctx, tx, uid, sid, []string{"stu"})
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `SELECT s.id::text, btrim(regexp_replace(concat_ws(' ', s.first_name, s.middle_name, s.last_name), '\s+', ' ', 'g')),
				(SELECT concat_ws(' ', c.name, sec.name) FROM student_enrollments e
					JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id AND y.deleted_at IS NULL
					JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
					JOIN sections sec ON sec.tenant_id = e.tenant_id AND sec.id = e.section_id
					WHERE e.student_id = s.id AND e.status = 'enrolled' AND e.deleted_at IS NULL
					ORDER BY y.is_current DESC, y.start_date DESC, e.created_at DESC LIMIT 1)
			FROM students s WHERE s.id = $1::uuid`, sid).Scan(&st.ID, &st.Name, &st.ClassName); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.today_view.read", ResourceType: "student", ResourceID: sid})
	})
	return st, err
}

// ErrModuleOff is returned by UpcomingEvents while the Academic module (holidays and the calendar) is off.
var ErrModuleOff = errors.New("selfservice: module off")

// UpcomingEvents lists the active holidays and calendar events that cover any day from `from` for `days` days, by
// date then title, at most max.
func (s Service) UpcomingEvents(ctx context.Context, from time.Time, days, max int) ([]Event, error) {
	out := []Event{}
	last := from.AddDate(0, 0, days-1)
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var on bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenant_modules WHERE enabled AND module_code = 'aca')`).Scan(&on); err != nil {
			return err
		}
		if !on {
			return ErrModuleOff
		}
		rows, err := tx.Query(ctx, `SELECT greatest(start_date, $1::date), title, kind FROM (
				SELECT start_date, end_date, title, 'holiday' AS kind FROM holidays WHERE status = 'active' AND deleted_at IS NULL
				UNION ALL
				SELECT start_date, end_date, title, 'event' FROM calendar_events WHERE status = 'active' AND deleted_at IS NULL) x
			WHERE start_date <= $2::date AND end_date >= $1::date
			ORDER BY 1, 2, 3 LIMIT $3`, from, last, max)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			if err := rows.Scan(&e.Date, &e.Title, &e.Kind); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}
