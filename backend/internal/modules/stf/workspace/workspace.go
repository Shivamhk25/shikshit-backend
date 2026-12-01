// Package workspace implements STF-01, the first screen of a staff member: their own class sections with today's
// attendance state, and the absence reports of this week for those sections.
//
// Rules enforced here (each has a test):
//   - "own class sections" are the caller's live class_section assignments (IAM-03) whose academic year is current or
//     covers today; a tenant-wide grant does not make every section the caller's own;
//   - only counts are returned (students, absence reports), never a student's details, so nothing here is audited;
//   - every query runs inside the caller's institute (row-level security).
package workspace

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Section is one of the caller's class sections.
type Section struct {
	ID, Name         string
	Students         int  // live, enrolled students
	AttendanceMarked bool // a register with at least one mark exists for today
}

// Service reads the workspace.
type Service struct {
	DB  tenancy.Beginner
	Now func() time.Time
}

// Today is the workspace's date in India (YYYY-MM-DD).
func (s Service) Today() string {
	if s.Now != nil {
		return feecollection.Today(s.Now())
	}
	return feecollection.Today(time.Now())
}

// Sections lists the caller's own class sections on day (India date, YYYY-MM-DD), by class order then name.
func (s Service) Sections(ctx context.Context, userID, day string) ([]Section, error) {
	out := []Section{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT csm.id::text, concat_ws(' ', c.name, sec.name),
				(SELECT count(*) FROM student_enrollments e WHERE e.tenant_id = csm.tenant_id AND e.year_id = csm.year_id AND e.class_id = csm.class_id
					AND e.section_id = csm.section_id AND e.status = 'enrolled' AND e.deleted_at IS NULL),
				EXISTS (SELECT 1 FROM attendance_registers r JOIN attendance_entries ae ON ae.tenant_id = r.tenant_id AND ae.register_id = r.id
					WHERE r.tenant_id = csm.tenant_id AND r.year_id = csm.year_id AND r.class_id = csm.class_id AND r.section_id = csm.section_id
					AND r.attendance_date = $2::date AND r.deleted_at IS NULL)
			FROM scope_assignments sa
			JOIN class_section_mappings csm ON csm.tenant_id = sa.tenant_id AND csm.id::text = sa.scope_ref AND csm.deleted_at IS NULL
			JOIN academic_years y ON y.tenant_id = csm.tenant_id AND y.id = csm.year_id AND y.deleted_at IS NULL
			JOIN classes c ON c.tenant_id = csm.tenant_id AND c.id = csm.class_id
			JOIN sections sec ON sec.tenant_id = csm.tenant_id AND sec.id = csm.section_id
			WHERE sa.user_id = $1::uuid AND sa.scope_type = 'class_section' AND sa.starts_at <= now() AND (sa.ends_at IS NULL OR sa.ends_at > now())
			AND (y.is_current OR $2::date BETWEEN y.start_date AND y.end_date)
			ORDER BY c.display_order, c.name, sec.name, csm.id`, userID, day)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Section
			if err := rows.Scan(&x.ID, &x.Name, &x.Students, &x.AttendanceMarked); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// Week returns the Monday and Sunday of the week of day (YYYY-MM-DD).
func Week(day string) (string, string) {
	d, _ := time.Parse("2006-01-02", day)
	monday := d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	return monday.Format("2006-01-02"), monday.AddDate(0, 0, 6).Format("2006-01-02")
}

// AbsencesThisWeek counts the live absence reports whose days away overlap the week of day, for students enrolled in
// the given class sections.
func (s Service) AbsencesThisWeek(ctx context.Context, sectionIDs []string, day string) (int, error) {
	n := 0
	if len(sectionIDs) == 0 {
		return 0, nil
	}
	from, to := Week(day)
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM student_absence_reports ar
			WHERE ar.deleted_at IS NULL AND ar.first_day_away <= $3::date AND ar.last_day_away >= $2::date
			AND EXISTS (SELECT 1 FROM student_enrollments se
				JOIN class_section_mappings csm ON csm.tenant_id = se.tenant_id AND csm.year_id = se.year_id AND csm.class_id = se.class_id
					AND csm.section_id = se.section_id AND csm.deleted_at IS NULL
				WHERE se.tenant_id = ar.tenant_id AND se.student_id = ar.student_id AND se.status = 'enrolled' AND se.deleted_at IS NULL
				AND csm.id::text = ANY($1::text[]))`, sectionIDs, from, to).Scan(&n)
	})
	return n, err
}
