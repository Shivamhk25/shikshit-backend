// Package dailydiary implements ACA-07 Daily Diary: what a class section was taught on a day, its homework and a note
// for families. Rules (CTO defaults, A-39):
//   - a caller limited to class sections (a teacher) reads and writes only the entries of those sections; any other
//     entry answers as if it did not exist (404), and another section in a write is "not found" on classSectionId;
//   - an entry can be changed or deleted only on its own date, India time, by anyone who may write it (409 day_closed);
//   - the date lies inside the class section's academic year, and homework is not due before the entry's date.
package dailydiary

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the entry does not exist in this institute or is outside the caller's class sections.
var ErrNotFound = resource.ErrNotFound

// ErrDayClosed refuses a change to an entry whose date is not today (India time).
var ErrDayClosed = resource.ConflictError{Code: "day_closed", Message: "A diary entry can only be changed or deleted on its own day."}

// Entry is a diary entry as the API shows it.
type Entry struct {
	ID             string    `json:"id"`
	ClassSectionID string    `json:"classSectionId"`
	ClassName      string    `json:"className"`
	Date           string    `json:"date"`
	SubjectID      *string   `json:"subjectId"`
	SubjectName    *string   `json:"subjectName"`
	Period         *int      `json:"period"`
	Taught         *string   `json:"taught"`
	Homework       string    `json:"homework"`
	HomeworkDue    *string   `json:"homeworkDue"`
	FamilyNote     *string   `json:"familyNote"`
	TeacherName    *string   `json:"teacherName"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	ClassSectionID string
	Date           string
	SubjectID      *string
	Period         *int
	Taught         *string
	Homework       string
	HomeworkDue    *string
	FamilyNote     *string
}

// Filter narrows a list. Date is one day; From and To bound a range (both inclusive).
type Filter struct{ ClassSectionID, Date, From, To string }

const t = "daily_diary_entries"

// ClassNameExpr and the other expressions read the names shown with an entry; they are used by SLF-04 as well.
const (
	ClassNameExpr = `(SELECT c.name || ' ' || s.name FROM class_section_mappings m
		JOIN classes c ON c.tenant_id = m.tenant_id AND c.id = m.class_id
		JOIN sections s ON s.tenant_id = m.tenant_id AND s.id = m.section_id
		WHERE m.tenant_id = daily_diary_entries.tenant_id AND m.id = daily_diary_entries.class_section_id)`
	SubjectNameExpr = `(SELECT x.name FROM subjects x WHERE x.tenant_id = daily_diary_entries.tenant_id AND x.id = daily_diary_entries.subject_id)`
	TeacherNameExpr = `(SELECT u.display_name FROM users u WHERE u.tenant_id = daily_diary_entries.tenant_id AND u.id = daily_diary_entries.created_by)`
)

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"date": "entry_date", "period": "period", "className": ClassNameExpr, "subjectName": SubjectNameExpr, "createdAt": "created_at"}

// DefaultSort shows the latest day first.
const DefaultSort = "-date"

const columns = `id::text, class_section_id::text, ` + ClassNameExpr + `, entry_date::text, subject_id::text, ` + SubjectNameExpr + `,
	period, taught, homework, homework_due::text, family_note, ` + TeacherNameExpr + `, created_at, updated_at`

func scan(r resource.Scanner) (Entry, error) {
	var e Entry
	var period *int16
	err := r.Scan(&e.ID, &e.ClassSectionID, &e.ClassName, &e.Date, &e.SubjectID, &e.SubjectName, &period, &e.Taught, &e.Homework,
		&e.HomeworkDue, &e.FamilyNote, &e.TeacherName, &e.CreatedAt, &e.UpdatedAt)
	if period != nil {
		p := int(*period)
		e.Period = &p
	}
	return e, err
}

func validDate(s string) bool {
	_, err := time.Parse(crud.DateLayout, s)
	return err == nil
}

// Normalise trims and validates one entry on its own; rules that need other records are in check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.ClassSectionID, in.Date, in.Homework = strings.TrimSpace(in.ClassSectionID), strings.TrimSpace(in.Date), strings.TrimSpace(in.Homework)
	in.SubjectID, in.Taught, in.HomeworkDue, in.FamilyNote = crud.TrimPtr(in.SubjectID), crud.TrimPtr(in.Taught), crud.TrimPtr(in.HomeworkDue), crud.TrimPtr(in.FamilyNote)
	refs.Require(&errs, "classSectionId", "a class section", in.ClassSectionID)
	if in.SubjectID != nil && !refs.IsUUID(*in.SubjectID) {
		errs.Add("subjectId", "not_found", "This subject does not exist.")
	}
	if in.Period != nil {
		errs.Range("period", "period", *in.Period, 1, 12)
	}
	errs.Optional("taught", "what was taught", in.Taught, 2000)
	errs.Required("homework", "homework", in.Homework, 2000)
	errs.Optional("familyNote", "note for families", in.FamilyNote, 1000)
	dateOK := validDate(in.Date)
	if !dateOK {
		errs.Add("date", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	if in.HomeworkDue != nil {
		switch {
		case !validDate(*in.HomeworkDue):
			errs.Add("homeworkDue", "invalid_date", "Enter the due date as YYYY-MM-DD.")
		case dateOK && *in.HomeworkDue < in.Date:
			errs.Add("homeworkDue", "before_date", "Homework cannot be due before the day it is given.")
		}
	}
	return in, errs.OrNil()
}

// Today is the date in India, in the form the API uses. A variable so tests can move the clock.
var Today = func() string { return time.Now().In(india).Format(crud.DateLayout) }

var india = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// inScope reports whether the caller may use class section mappingID: no class-section limit, or one of the caller's.
func inScope(ctx context.Context, mappingID string) bool {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return true
	}
	for _, id := range ids {
		if id == mappingID {
			return true
		}
	}
	return false
}

// existing checks that the caller may change entry id: in their class sections (else not found) and dated today (else
// day closed). It must run inside the write transaction.
func existing(ctx context.Context, tx pgx.Tx, id string) error {
	var mapping, date string
	err := tx.QueryRow(ctx, `SELECT class_section_id::text, entry_date::text FROM daily_diary_entries WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&mapping, &date)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !inScope(ctx, mapping) {
		return ErrNotFound
	}
	if date != Today() {
		return ErrDayClosed
	}
	return nil
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	if id != "" {
		if err := existing(ctx, tx, id); err != nil {
			return err
		}
	}
	var fe crud.FieldErrors
	var start, end string
	err := tx.QueryRow(ctx, `SELECT y.start_date::text, y.end_date::text FROM class_section_mappings m
		JOIN academic_years y ON y.tenant_id = m.tenant_id AND y.id = m.year_id AND y.deleted_at IS NULL
		WHERE m.id::text = $1 AND m.deleted_at IS NULL`, in.ClassSectionID).Scan(&start, &end)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && !inScope(ctx, in.ClassSectionID)):
		// another teacher's section is reported exactly like a missing one
		fe.Add("classSectionId", "not_found", "This class section does not exist.")
	case err != nil:
		return err
	case in.Date < start || in.Date > end:
		fe.Add("date", "outside_year", "The date must be inside the academic year ("+start+" to "+end+").")
	}
	if in.SubjectID != nil {
		if err := refs.Live(ctx, tx, &fe, "subjectId", "subjects", *in.SubjectID); err != nil {
			return err
		}
	}
	return fe.OrNil()
}

var spec = resource.Spec[Entry, Input]{
	Table: t, Action: "daily_diary", ResourceType: "daily_diary_entry",
	Columns: columns, Scan: scan, ID: func(e Entry) string { return e.ID },
	WriteColumns: []string{"class_section_id", "entry_date", "subject_id", "period", "taught", "homework", "homework_due", "family_note"},
	Args: func(in Input) []any {
		return []any{in.ClassSectionID, in.Date, in.SubjectID, in.Period, in.Taught, in.Homework, in.HomeworkDue, in.FamilyNote}
	},
	SearchColumns: []string{"homework", "taught", "family_note", SubjectNameExpr},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise:    Normalise,
	Check:        check,
	BeforeDelete: existing,
	Constraints: map[string]crud.FieldError{
		"daily_diary_entries_tenant_id_class_section_id_fkey": {Field: "classSectionId", Code: "not_found", Message: "This class section does not exist."},
		"daily_diary_entries_tenant_id_subject_id_fkey":       {Field: "subjectId", Code: "not_found", Message: "This subject does not exist."},
		"daily_diary_entries_due_ck":                          {Field: "homeworkDue", Code: "before_date", Message: "Homework cannot be due before the day it is given."},
	},
}

// Service reads and writes diary entries.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Entry, Input] {
	return resource.Store[Entry, Input]{DB: s.DB, Spec: spec}
}

// scopeCond is the caller's class-section limit as a list condition, if one applies.
func scopeCond(ctx context.Context) (resource.Cond, bool) {
	ids, limited := scope.ClassSections(ctx)
	if !limited {
		return resource.Cond{}, false
	}
	return resource.Cond{SQL: "class_section_id::text = ANY(?)", Args: []any{ids}}, true
}

// List returns one page, narrowed to the caller's class sections.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Entry], error) {
	var conds []resource.Cond
	for _, c := range []struct{ sql, v string }{
		{"class_section_id::text = ?", f.ClassSectionID}, {"entry_date = ?::date", f.Date}, {"entry_date >= ?::date", f.From}, {"entry_date <= ?::date", f.To},
	} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.sql, Args: []any{c.v}})
		}
	}
	if c, ok := scopeCond(ctx); ok {
		conds = append(conds, c)
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one entry; one outside the caller's class sections is not found.
func (s Service) Get(ctx context.Context, id string) (Entry, error) {
	var out Entry
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		where, args := "id::text = $1", []any{id}
		if ids, limited := scope.ClassSections(ctx); limited {
			where, args = where+" AND class_section_id::text = ANY($2)", append(args, ids)
		}
		e, found, err := s.store().FindIn(ctx, tx, where, args...)
		if err == nil && !found {
			err = ErrNotFound
		}
		out = e
		return err
	})
	return out, err
}

// Create adds an entry.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Entry, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an entry's fields, only on its own day.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Entry, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an entry, only on its own day.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
