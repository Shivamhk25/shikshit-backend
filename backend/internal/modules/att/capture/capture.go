// Package capture implements ATT-01 Capture Attendance: the roster of one class section on one day and the bulk save of
// its marks. The first save of a day creates the register (ATT-09); every student is marked with an ATT-08 status.
package capture

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the class section does not exist that year or is not one of the caller's.
var ErrNotFound = resource.ErrNotFound

// MaxRows is the most marks one save accepts.
const MaxRows = 200

// Ref is an id with a name.
type Ref struct{ ID, Name string }

// Status is an active attendance status.
type Status struct {
	ID, Code, Name, Category, Color string
	IsDefault                       bool
}

// Student is one student of the class section with their mark for the day.
type Student struct {
	StudentID, Name, RegistrationCode string
	RollNumber                        *string
	StatusID                          *string
	Marked, EarlyCheckout             bool
	Note                              *string
	// OnApprovedLeave says an approved leave request (SLF-08) covers the day; the mark stays the teacher's (A-38).
	OnApprovedLeave bool
}

// Register is the day's register, once saved.
type Register struct{ ID, Code string }

// Sheet is the roster of one class section on one day.
type Sheet struct {
	Year, Class, Section Ref
	Date                 string
	Register             *Register
	Statuses             []Status
	Students             []Student
	// Locked says the day can no longer be changed by most people; LocksAt is when it locks (or locked).
	Locked   bool
	LocksAt  time.Time
	Editable bool // whether this caller may save this day now
}

// Row is one student's mark in a save.
type Row struct {
	StudentID, StatusID string
	EarlyCheckout       bool
	Note                *string
}

// SaveInput saves the marks of a class section for one day.
type SaveInput struct {
	YearID, ClassID, SectionID, Date string
	Rows                             []Row
	Rights                           Rights
}

// Result says what a save did.
type Result struct {
	RegisterID, RegisterCode    string
	Created, Updated, Unchanged int
	// Notified is how many parent accounts were told their child was marked absent.
	Notified int
}

// KindAbsent is the notification a parent gets when their child is marked absent.
const KindAbsent = "attendance.absent"

// Service reads and saves the marks.
type Service struct{ DB tenancy.Beginner }

func parseDate(v string) (string, error) {
	v = strings.TrimSpace(v)
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return "", crud.FieldErrors{{Field: "date", Code: "invalid_date", Message: "Enter the date as YYYY-MM-DD."}}
	}
	return v, nil
}

// section checks the class section exists that year and is one of the caller's, and that the date is inside the year.
func section(ctx context.Context, tx pgx.Tx, in SaveInput) (year, class, sec Ref, err error) {
	var mapping string
	err = tx.QueryRow(ctx, `SELECT m.id::text, y.name, c.name, sc.name FROM class_section_mappings m
		JOIN academic_years y ON y.tenant_id = m.tenant_id AND y.id = m.year_id
		JOIN classes c ON c.tenant_id = m.tenant_id AND c.id = m.class_id
		JOIN sections sc ON sc.tenant_id = m.tenant_id AND sc.id = m.section_id
		WHERE m.year_id::text = $1 AND m.class_id::text = $2 AND m.section_id::text = $3 AND m.deleted_at IS NULL`, in.YearID, in.ClassID, in.SectionID).
		Scan(&mapping, &year.Name, &class.Name, &sec.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return year, class, sec, ErrNotFound
	}
	if err != nil {
		return
	}
	if ids, limited := scope.ClassSections(ctx); limited {
		found := false
		for _, id := range ids {
			if id == mapping {
				found = true
			}
		}
		if !found {
			return year, class, sec, ErrNotFound
		}
	}
	year.ID, class.ID, sec.ID = in.YearID, in.ClassID, in.SectionID
	start, end, e := yearcheck.Dates(ctx, tx, in.YearID)
	if e != nil {
		return year, class, sec, e
	}
	if in.Date < start || in.Date > end {
		err = crud.FieldErrors{{Field: "date", Code: "outside_year", Message: "The date must be inside the academic year (" + start + " to " + end + ")."}}
	}
	return
}

func statuses(ctx context.Context, tx pgx.Tx) ([]Status, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, code, name, category, color, is_default FROM attendance_statuses
		WHERE status = 'active' AND deleted_at IS NULL ORDER BY display_order, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Status{}
	for rows.Next() {
		var s Status
		if err := rows.Scan(&s.ID, &s.Code, &s.Name, &s.Category, &s.Color, &s.IsDefault); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Get returns the roster. The read is audited (the marks of children), with the class section and the day.
func (s Service) Get(ctx context.Context, a audit.Actor, yearID, classID, sectionID, date string, r Rights) (Sheet, error) {
	date, err := parseDate(date)
	if err != nil {
		return Sheet{}, err
	}
	var out Sheet
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		y, c, sc, err := section(ctx, tx, SaveInput{YearID: yearID, ClassID: classID, SectionID: sectionID, Date: date})
		if err != nil {
			return err
		}
		out = Sheet{Year: y, Class: c, Section: sc, Date: date, Students: []Student{}}
		if out.Statuses, err = statuses(ctx, tx); err != nil {
			return err
		}
		if out.Locked, out.LocksAt, err = lockOf(ctx, tx, date); err != nil {
			return err
		}
		out.Editable = r.Create && (!out.Locked || mayChangeLocked(ctx, r))
		var def *string
		for _, st := range out.Statuses {
			if st.IsDefault {
				id := st.ID
				def = &id
			}
		}
		var regID *string
		var reg Register
		err = tx.QueryRow(ctx, `SELECT id::text, code FROM attendance_registers WHERE year_id::text = $1 AND class_id::text = $2 AND section_id::text = $3
			AND attendance_date = $4::date AND deleted_at IS NULL`, yearID, classID, sectionID, date).Scan(&reg.ID, &reg.Code)
		if err == nil {
			regID, out.Register = &reg.ID, &reg
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT st.id::text, btrim(st.first_name || ' ' || COALESCE(st.middle_name || ' ', '') || COALESCE(st.last_name, '')), st.registration_code, e.roll_number,
				en.status_id::text, COALESCE(en.early_checkout, false), en.note,
				EXISTS (SELECT 1 FROM student_leave_requests lr WHERE lr.tenant_id = e.tenant_id AND lr.student_id = e.student_id
					AND lr.status = 'approved' AND lr.deleted_at IS NULL AND $5::date BETWEEN lr.first_day_away AND lr.last_day_away)
			FROM student_enrollments e
			JOIN students st ON st.tenant_id = e.tenant_id AND st.id = e.student_id AND st.deleted_at IS NULL
			LEFT JOIN attendance_entries en ON en.tenant_id = e.tenant_id AND en.student_id = e.student_id AND en.register_id::text = $4
			WHERE e.year_id::text = $1 AND e.class_id::text = $2 AND e.section_id::text = $3 AND e.status = 'enrolled' AND e.deleted_at IS NULL
			ORDER BY NULLIF(regexp_replace(e.roll_number, '\D', '', 'g'), '')::numeric NULLS LAST, e.roll_number NULLS LAST, 2, st.id`,
			yearID, classID, sectionID, regID, date)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st Student
			if err := rows.Scan(&st.StudentID, &st.Name, &st.RegistrationCode, &st.RollNumber, &st.StatusID, &st.EarlyCheckout, &st.Note, &st.OnApprovedLeave); err != nil {
				return err
			}
			st.Marked = st.StatusID != nil
			if !st.Marked {
				st.StatusID = def
			}
			out.Students = append(out.Students, st)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.Record(ctx, tx, a, audit.Entry{Action: "capture_attendance.view", ResourceType: "attendance_register",
			After: map[string]any{"yearId": yearID, "classId": classID, "sectionId": sectionID, "date": date}})
	})
	return out, err
}

// Save writes the marks of one class section for one day, all or nothing. The register of the day is created when
// missing. Saving the same marks twice changes nothing.
func (s Service) Save(ctx context.Context, a audit.Actor, in SaveInput) (Result, error) {
	date, err := parseDate(in.Date)
	if err != nil {
		return Result{}, err
	}
	in.Date = date
	if len(in.Rows) == 0 || len(in.Rows) > MaxRows {
		return Result{}, crud.FieldErrors{{Field: "rows", Code: "invalid_count", Message: fmt.Sprintf("Send between 1 and %d rows.", MaxRows)}}
	}
	var fe crud.FieldErrors
	seen := map[string]bool{}
	for i := range in.Rows {
		r := &in.Rows[i]
		r.StudentID, r.StatusID, r.Note = strings.TrimSpace(r.StudentID), strings.TrimSpace(r.StatusID), crud.TrimPtr(r.Note)
		key := "rows[" + r.StudentID + "]."
		if seen[r.StudentID] {
			fe.Add(key+"studentId", "duplicate_student", "This student is listed twice.")
		}
		seen[r.StudentID] = true
		fe.Optional(key+"note", "note", r.Note, 500)
	}
	if err := fe.OrNil(); err != nil {
		return Result{}, err
	}
	var out Result
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, _, _, err := section(ctx, tx, in); err != nil {
			return err
		}
		locked, _, err := lockOf(ctx, tx, in.Date)
		if err != nil {
			return err
		}
		if locked && !mayChangeLocked(ctx, in.Rights) {
			return ErrLocked
		}
		ids, stat, early, notes := make([]string, len(in.Rows)), make([]string, len(in.Rows)), make([]bool, len(in.Rows)), make([]*string, len(in.Rows))
		for i, r := range in.Rows {
			ids[i], stat[i], early[i], notes[i] = r.StudentID, r.StatusID, r.EarlyCheckout, r.Note
		}
		// every student must be enrolled in this class section that year
		enrolled := map[string]bool{}
		rows, err := tx.Query(ctx, `SELECT e.student_id::text FROM student_enrollments e WHERE e.student_id::text = ANY($4) AND e.year_id::text = $1 AND e.class_id::text = $2
			AND e.section_id::text = $3 AND e.status = 'enrolled' AND e.deleted_at IS NULL`, in.YearID, in.ClassID, in.SectionID, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			enrolled[id] = true
		}
		rows.Close()
		active := map[string]string{}   // status id -> status ("active"/"inactive"), live ones only
		category := map[string]string{} // status id -> category
		names := map[string]string{}    // status id -> name
		srows, err := tx.Query(ctx, `SELECT id::text, status, category, name FROM attendance_statuses WHERE id::text = ANY($1) AND deleted_at IS NULL`, stat)
		if err != nil {
			return err
		}
		for srows.Next() {
			var id, st, cat, name string
			if err := srows.Scan(&id, &st, &cat, &name); err != nil {
				return err
			}
			active[id], category[id], names[id] = st, cat, name
		}
		srows.Close()
		var fe crud.FieldErrors
		for _, r := range in.Rows {
			key := "rows[" + r.StudentID + "]."
			if !enrolled[r.StudentID] {
				fe.Add(key+"studentId", "not_in_section", "This student is not enrolled in this class section for this year.")
			}
			switch active[r.StatusID] {
			case "":
				fe.Add(key+"statusId", "status_not_found", "This attendance status does not exist.")
			case "inactive":
				fe.Add(key+"statusId", "status_inactive", "This attendance status is not in use.")
			}
		}
		if err := fe.OrNil(); err != nil {
			return err
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		// one register per class section per day: take turns when two people save the same day
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tn.ID+"|"+in.YearID+"|"+in.ClassID+"|"+in.SectionID+"|"+in.Date); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT id::text, code FROM attendance_registers WHERE year_id::text = $1 AND class_id::text = $2 AND section_id::text = $3
			AND attendance_date = $4::date AND deleted_at IS NULL`, in.YearID, in.ClassID, in.SectionID, in.Date).Scan(&out.RegisterID, &out.RegisterCode)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `INSERT INTO attendance_registers (tenant_id, code, year_id, class_id, section_id, attendance_date, created_by, updated_by)
				VALUES ($1, '', $2::uuid, $3::uuid, $4::uuid, $5::date, $6::uuid, $6::uuid) RETURNING id::text, code`,
				tn.ID, in.YearID, in.ClassID, in.SectionID, in.Date, a.UserID).Scan(&out.RegisterID, &out.RegisterCode)
		}
		if err != nil {
			return err
		}
		// who was already absent on this register: they are not told again when the sheet is saved once more
		wasAbsent := map[string]bool{}
		prows, err := tx.Query(ctx, `SELECT en.student_id::text FROM attendance_entries en JOIN attendance_statuses st ON st.tenant_id = en.tenant_id AND st.id = en.status_id
			WHERE en.register_id::text = $1 AND st.category = 'absent'`, out.RegisterID)
		if err != nil {
			return err
		}
		for prows.Next() {
			var id string
			if err := prows.Scan(&id); err != nil {
				return err
			}
			wasAbsent[id] = true
		}
		prows.Close()
		// one statement for the whole class: changed rows are counted by xmax (0 = inserted)
		trows, err := tx.Query(ctx, `INSERT INTO attendance_entries AS en (tenant_id, register_id, student_id, status_id, early_checkout, note, marked_by)
			SELECT $1::uuid, $2::uuid, s.student_id, s.status_id, s.early, s.note, $3::uuid
			FROM unnest($4::uuid[], $5::uuid[], $6::bool[], $7::text[]) AS s(student_id, status_id, early, note)
			ON CONFLICT (tenant_id, register_id, student_id) DO UPDATE SET status_id = EXCLUDED.status_id, early_checkout = EXCLUDED.early_checkout,
				note = EXCLUDED.note, marked_by = EXCLUDED.marked_by
			WHERE (en.status_id, en.early_checkout, en.note) IS DISTINCT FROM (EXCLUDED.status_id, EXCLUDED.early_checkout, EXCLUDED.note)
			RETURNING (xmax = 0)`, tn.ID, out.RegisterID, a.UserID, ids, stat, early, notes)
		if err != nil {
			return err
		}
		for trows.Next() {
			var inserted bool
			if err := trows.Scan(&inserted); err != nil {
				return err
			}
			if inserted {
				out.Created++
			} else {
				out.Updated++
			}
		}
		trows.Close()
		if err := trows.Err(); err != nil {
			return err
		}
		out.Unchanged = len(in.Rows) - out.Created - out.Updated
		for _, r := range in.Rows {
			if category[r.StatusID] != "absent" || wasAbsent[r.StudentID] {
				continue
			}
			n, err := tellParents(ctx, tx, r.StudentID, names[r.StatusID], in.Date)
			if err != nil {
				return err
			}
			out.Notified += n
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "capture_attendance.save", ResourceType: "attendance_register", ResourceID: out.RegisterID,
			After: map[string]any{"date": in.Date, "rows": len(in.Rows), "created": out.Created, "updated": out.Updated, "unchanged": out.Unchanged, "notified": out.Notified}})
	})
	return out, err
}

// tellParents sends an in-app notification to every active parent account linked to the student (not those marked
// no_access, for example under a custody order), inside the save's transaction. It returns how many were told.
func tellParents(ctx context.Context, tx pgx.Tx, studentID, statusName, date string) (int, error) {
	var first string
	if err := tx.QueryRow(ctx, `SELECT first_name FROM students WHERE id::text = $1`, studentID).Scan(&first); err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT u.id::text FROM student_guardians sg
		JOIN guardians g ON g.tenant_id = sg.tenant_id AND g.id = sg.guardian_id AND g.deleted_at IS NULL
		JOIN users u ON u.tenant_id = sg.tenant_id AND u.person_type = 'guardian' AND u.person_id = sg.guardian_id AND u.deleted_at IS NULL AND u.status = 'active'
		WHERE sg.student_id::text = $1 AND sg.deleted_at IS NULL AND NOT sg.no_access`, studentID)
	if err != nil {
		return 0, err
	}
	var who []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		who = append(who, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(who) == 0 {
		return 0, err
	}
	title := first + " was marked " + strings.ToLower(statusName) + " on " + date
	if len([]rune(title)) > notify.MaxTitle {
		title = string([]rune(title)[:notify.MaxTitle])
	}
	err = notify.Notify(ctx, tx, who, notify.Notification{Kind: KindAbsent, Title: title,
		Body: "If this is wrong, please contact the class teacher or the school office."})
	return len(who), err
}
