// Package selfservice implements what a signed-in parent reads about one of their children, or a student about
// themselves: the profile behind the child switcher (SLF-01), the child's photo, and the monthly attendance calendar
// (SLF-03).
//
// Rules enforced here (each has a test):
//   - a parent reads only a child stuscope.ChildOfAccount allows (linked guardian, not "no access", nothing deleted,
//     same institute), and a student account only its own student record (stuscope.SelfOrChildOfAccount, founder
//     A-35); any other student, or a malformed id, is ErrNotFound, so ids cannot be probed;
//   - nothing is returned while the Students module is off, and no calendar while Attendance is off (ErrNotFound);
//   - contact details, the APAAR ID, remarks and the notes and reporter of absence reports are never read; the
//     teacher's note on the kept mark of a day is returned (founder A-35);
//   - every successful read is recorded in the audit trail (personal data of a child).
package selfservice

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned for a child the account may not see, a malformed id, or a module that is off.
var ErrNotFound = errors.New("selfservice: not found")

// Service reads a parent's children's data. Every method runs in the caller's institute (row-level security).
type Service struct{ DB tenancy.Beginner }

// Enrollment is where the child sits: class, section and roll number of one academic year.
type Enrollment struct {
	YearName, ClassName, SectionName string
	RollNumber                       *string
}

// Profile is what a parent sees about one child, or a student about themselves (SLF-01).
type Profile struct {
	StudentID, Name, RegistrationCode, Gender, Status string
	Relation                                          *string // the parent account's relation; nil for the student's own account
	DateOfBirth                                       time.Time
	AdmissionDate                                     *time.Time
	Enrollment                                        *Enrollment
}

// child reports whether the account may see the student (its child, or its own student record) while every given
// module is on. The student id must already be a parsed uuid.
func child(ctx context.Context, tx pgx.Tx, userID, studentID string, modules []string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students s WHERE s.id = $2::uuid AND s.deleted_at IS NULL
		AND (SELECT count(DISTINCT tm.module_code) FROM tenant_modules tm WHERE tm.enabled AND tm.module_code = ANY($3::text[])) = cardinality($3::text[])
		AND `+stuscope.SelfOrChildOfAccount("s.id", "$1")+`)`, userID, studentID, modules).Scan(&ok)
	return ok, err
}

// MaySee reports whether the account may see the student in self-service while the Students module is on (the photo
// operation checks this before the file service signs a link). A malformed id is false.
func (s Service) MaySee(ctx context.Context, userID, studentID string) (bool, error) {
	uid, sid, ok := ids(userID, studentID)
	if !ok {
		return false, nil
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ok, err = child(ctx, tx, uid, sid, []string{"stu"})
		return err
	})
	return ok, err
}

// ids parses both ids; a malformed one means "not found".
func ids(userID, studentID string) (string, string, bool) {
	u, err := uuid.Parse(userID)
	if err != nil {
		return "", "", false
	}
	s, err := uuid.Parse(studentID)
	if err != nil {
		return "", "", false
	}
	return u.String(), s.String(), true
}

// ChildProfile returns the profile of one of the account's children and records the read.
func (s Service) ChildProfile(ctx context.Context, a audit.Actor, userID, studentID string) (Profile, error) {
	var p Profile
	uid, sid, ok := ids(userID, studentID)
	if !ok {
		return p, ErrNotFound
	}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := child(ctx, tx, uid, sid, []string{"stu"})
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `SELECT s.id::text,
				btrim(regexp_replace(concat_ws(' ', s.first_name, s.middle_name, s.last_name), '\s+', ' ', 'g')),
				s.registration_code, s.gender, s.date_of_birth, s.admission_date, s.status,
				(SELECT sg.relation FROM student_guardians sg JOIN users u ON u.tenant_id = sg.tenant_id AND u.person_type = 'guardian' AND u.person_id = sg.guardian_id
					WHERE sg.student_id = s.id AND sg.deleted_at IS NULL AND NOT sg.no_access AND u.id = $1::uuid LIMIT 1)
			FROM students s WHERE s.id = $2::uuid`, uid, sid).Scan(&p.StudentID, &p.Name, &p.RegistrationCode, &p.Gender,
			&p.DateOfBirth, &p.AdmissionDate, &p.Status, &p.Relation); err != nil {
			return err
		}
		// the current year's live enrollment, else the latest live one by year start
		var e Enrollment
		err = tx.QueryRow(ctx, `SELECT y.name, c.name, sec.name, e.roll_number FROM student_enrollments e
			JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id AND y.deleted_at IS NULL
			JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
			JOIN sections sec ON sec.tenant_id = e.tenant_id AND sec.id = e.section_id
			WHERE e.student_id = $1::uuid AND e.status = 'enrolled' AND e.deleted_at IS NULL
			ORDER BY y.is_current DESC, y.start_date DESC, e.created_at DESC LIMIT 1`, sid).Scan(&e.YearName, &e.ClassName, &e.SectionName, &e.RollNumber)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			p.Enrollment = &e
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.child_profile.read", ResourceType: "student", ResourceID: sid})
	})
	return p, err
}
