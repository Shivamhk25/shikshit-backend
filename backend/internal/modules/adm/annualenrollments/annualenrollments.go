// Package annualenrollments implements ADM-07, the enrolment status of every student for one academic year. It is a
// read-only view over students (STU) and student_enrollments (STU-02): a student with no live enrollment in the year is
// "not_enrolled" (still to be re-enrolled). Enrollments are created, changed and removed through /student-enrollments
// (or promotions); this package never writes them. Student names are personal data: the list read is audited (counts
// are not), and only tenant-wide grants may use it (see scopedResources in the API access table).
package annualenrollments

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// NotEnrolled is the status of a student who has no live enrollment in the year.
const NotEnrolled = "not_enrolled"

// Statuses are the values the status filter accepts.
var Statuses = []string{"enrolled", "withdrawn", "completed", NotEnrolled}

// Row is one student's status for the year. The enrollment fields are nil when Status is not_enrolled.
type Row struct {
	StudentID, RegistrationCode, StudentName, Status string
	EnrollmentID, ClassID, ClassName                 *string
	SectionID, SectionName, RollNumber               *string
	EnrollmentDate                                   *string
}

// Filter selects the year (required) and narrows the list. ClassID matches enrolled rows only.
type Filter struct{ YearID, ClassID, Status string }

// Counts is the number of students in each status for the year. Total is their sum.
type Counts struct{ Enrolled, Withdrawn, Completed, NotEnrolled, Total int }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"studentName": "student_name", "registrationCode": "registration_code", "className": "class_name", "status": "status"}

// DefaultSort lists by student name.
const DefaultSort = "studentName"

// Service reads the annual enrollment status.
type Service struct{ DB tenancy.Beginner }

// population is every live student who is active, plus any student who has an enrollment in the year (so a student
// who left mid-year still shows with their withdrawn or completed row). $1 is the year.
const population = `FROM students s
	LEFT JOIN student_enrollments e ON e.tenant_id = s.tenant_id AND e.student_id = s.id AND e.year_id = $1::uuid AND e.deleted_at IS NULL
	LEFT JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
	LEFT JOIN sections sc ON sc.tenant_id = e.tenant_id AND sc.id = e.section_id
	WHERE s.deleted_at IS NULL AND (s.status = 'active' OR e.id IS NOT NULL)`

const statusExpr = `COALESCE(e.status, 'not_enrolled')`

func yearExists(ctx context.Context, tx pgx.Tx, yearID string) error {
	_, _, err := yearcheck.Dates(ctx, tx, yearID)
	return err
}

// List returns one page. The read and its audit row (paging and filters, never the search text) commit together.
func (s Service) List(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Row], error) {
	page := crud.Page[Row]{Page: q.Page, Size: q.Size, Items: []Row{}}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := yearExists(ctx, tx, f.YearID); err != nil {
			return err
		}
		where, args := ` AND ($2 = '' OR e.class_id::text = $2) AND ($3 = '' OR `+statusExpr+` = $3)
			AND ($4 = '' OR s.registration_code ILIKE $5 ESCAPE '\' OR btrim(s.first_name || ' ' || COALESCE(s.last_name, '')) ILIKE $5 ESCAPE '\')`,
			[]any{f.YearID, f.ClassID, f.Status, q.Search, crud.LikePattern(q.Search)}
		if err := tx.QueryRow(ctx, `SELECT count(*) `+population+where, args...).Scan(&page.Total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT s.id::text, s.registration_code, btrim(s.first_name || ' ' || COALESCE(s.last_name, '')) AS student_name,
			`+statusExpr+` AS status, e.id::text, e.class_id::text, c.name AS class_name, e.section_id::text, sc.name, e.roll_number, e.enrollment_date::text `+
			population+where+` ORDER BY `+q.OrderBy+`, s.id LIMIT `+itoa(q.Size)+` OFFSET `+itoa(q.Offset()), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Row
			if err := rows.Scan(&r.StudentID, &r.RegistrationCode, &r.StudentName, &r.Status, &r.EnrollmentID, &r.ClassID, &r.ClassName,
				&r.SectionID, &r.SectionName, &r.RollNumber, &r.EnrollmentDate); err != nil {
				return err
			}
			page.Items = append(page.Items, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "annual_enrollments.list", ResourceType: "annual_enrollment",
			After: map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "yearId": f.YearID, "classId": f.ClassID, "status": f.Status}})
	})
	return page, err
}

// Counts returns how many students are in each status for the year. Only numbers leave, so the read is not audited.
func (s Service) Counts(ctx context.Context, yearID string) (Counts, error) {
	var c Counts
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := yearExists(ctx, tx, yearID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE `+statusExpr+` = 'enrolled'), count(*) FILTER (WHERE `+statusExpr+` = 'withdrawn'),
			count(*) FILTER (WHERE `+statusExpr+` = 'completed'), count(*) FILTER (WHERE `+statusExpr+` = 'not_enrolled'), count(*) `+population, yearID).
			Scan(&c.Enrolled, &c.Withdrawn, &c.Completed, &c.NotEnrolled, &c.Total)
	})
	return c, err
}

func itoa(n int) string { return strconv.Itoa(n) }
