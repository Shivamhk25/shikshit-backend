package selfservice

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dailydiary"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// DiaryEntry is a daily diary entry (ACA-07) as a family sees it.
type DiaryEntry struct {
	ID                                           string
	SubjectName, Taught, FamilyNote, TeacherName *string
	Period                                       *int
	Homework                                     string
	HomeworkDue                                  *time.Time
}

// DiaryDay is one day of the week with its entries.
type DiaryDay struct {
	Date    time.Time
	Entries []DiaryEntry
}

// DiaryWeek is the Monday-to-Sunday week of a child's class diary (SLF-04).
type DiaryWeek struct {
	WeekOf time.Time // the Monday
	Days   []DiaryDay
}

// WeekBounds returns the Monday and the Sunday of the week that contains day.
func WeekBounds(day time.Time) (monday, sunday time.Time) {
	monday = day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	return monday, monday.AddDate(0, 0, 6)
}

// Diary returns the week containing weekOf ("YYYY-MM-DD"; today in India when empty) of the diary of the child's
// current class section, and records the read. A bad weekOf is a crud.FieldErrors; a child the account may not see,
// or the Students or Academic module off, is ErrNotFound.
func (s Service) Diary(ctx context.Context, a audit.Actor, userID, studentID, weekOf string) (DiaryWeek, error) {
	var w DiaryWeek
	if weekOf == "" {
		weekOf = dailydiary.Today()
	}
	day, err := time.Parse(crud.DateLayout, weekOf)
	if err != nil {
		return w, crud.FieldErrors{{Field: "weekOf", Code: "invalid_date", Message: "Give the week as a day, YYYY-MM-DD."}}
	}
	monday, sunday := WeekBounds(day)
	w.WeekOf = monday
	w.Days = make([]DiaryDay, 7)
	for i := range w.Days {
		w.Days[i] = DiaryDay{Date: monday.AddDate(0, 0, i), Entries: []DiaryEntry{}}
	}
	uid, sid, ok := ids(userID, studentID)
	if !ok {
		return w, ErrNotFound
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := child(ctx, tx, uid, sid, []string{"stu", "aca"})
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		// the class section of the current year's live enrollment, else the latest live one (as the profile shows)
		var mapping string
		err = tx.QueryRow(ctx, `SELECT m.id::text FROM student_enrollments e
			JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id AND y.deleted_at IS NULL
			JOIN class_section_mappings m ON m.tenant_id = e.tenant_id AND m.year_id = e.year_id AND m.class_id = e.class_id
				AND m.section_id = e.section_id AND m.deleted_at IS NULL
			WHERE e.student_id = $1::uuid AND e.status = 'enrolled' AND e.deleted_at IS NULL
			ORDER BY y.is_current DESC, y.start_date DESC, e.created_at DESC LIMIT 1`, sid).Scan(&mapping)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			if err := weekEntries(ctx, tx, mapping, monday, sunday, w.Days); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.diary.read", ResourceType: "student", ResourceID: sid,
			After: map[string]any{"weekOf": monday.Format(crud.DateLayout)}})
	})
	return w, err
}

func weekEntries(ctx context.Context, tx pgx.Tx, mapping string, monday, sunday time.Time, days []DiaryDay) error {
	rows, err := tx.Query(ctx, `SELECT id::text, entry_date, `+dailydiary.SubjectNameExpr+`, period, taught, homework, homework_due,
			family_note, `+dailydiary.TeacherNameExpr+`
		FROM daily_diary_entries
		WHERE class_section_id = $1::uuid AND deleted_at IS NULL AND entry_date BETWEEN $2::date AND $3::date
		ORDER BY entry_date, period NULLS FIRST, created_at, id`, mapping, monday, sunday)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e DiaryEntry
		var date time.Time
		var period *int16
		if err := rows.Scan(&e.ID, &date, &e.SubjectName, &period, &e.Taught, &e.Homework, &e.HomeworkDue, &e.FamilyNote, &e.TeacherName); err != nil {
			return err
		}
		if period != nil {
			p := int(*period)
			e.Period = &p
		}
		i := int(date.Sub(monday).Hours() / 24)
		if i >= 0 && i < len(days) {
			days[i].Entries = append(days[i].Entries, e)
		}
	}
	return rows.Err()
}
