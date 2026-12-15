// Package onlineregistrations implements ADM-01 Online Registrations: applications a family sent in online. Staff list
// and view them (every read is audited) and change their status. Turning one into a student registration or a student
// is a later step. Rows are written by Submit, which a public endpoint will call once it is approved (see the
// migration); no HTTP route creates them yet.
package onlineregistrations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/students"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the registration does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Statuses are where an application stands (the same words as student registrations).
var Statuses = []string{"submitted", "under_review", "accepted", "rejected", "withdrawn"}

// Registration is an online registration as the API shows it.
type Registration struct {
	ID            string    `json:"id"`
	Reference     string    `json:"reference"`
	FirstName     string    `json:"firstName"`
	LastName      *string   `json:"lastName"`
	FullName      string    `json:"fullName"`
	DateOfBirth   string    `json:"dateOfBirth"`
	Gender        *string   `json:"gender"`
	GuardianName  string    `json:"guardianName"`
	GuardianPhone string    `json:"guardianPhone"`
	ClassID       string    `json:"classId"`
	ClassName     string    `json:"className"`
	YearID        string    `json:"yearId"`
	YearName      string    `json:"yearName"`
	Status        string    `json:"status"`
	ConsentGiven  bool      `json:"consentGiven"`
	SubmittedAt   time.Time `json:"submittedAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// Input is what Submit accepts. ConsentGiven must be true: the guardian agreed to the school holding the details.
type Input struct {
	FirstName     string
	LastName      *string
	DateOfBirth   string
	Gender        *string
	GuardianName  string
	GuardianPhone string
	ClassID       string
	YearID        string
	ConsentGiven  bool
}

// Filter narrows a list.
type Filter struct{ Status, ClassID, YearID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"reference": "reference", "applicant": "lower(first_name), lower(last_name)", "status": "status", "submittedAt": "submitted_at"}

// DefaultSort lists the newest first.
const DefaultSort = "-submittedAt"

const columns = `id::text, reference, first_name, last_name, concat_ws(' ', first_name, last_name) AS full_name, date_of_birth::text, gender,
	guardian_name, guardian_phone, class_id::text,
	(SELECT c.name FROM classes c WHERE c.tenant_id = online_registrations.tenant_id AND c.id = online_registrations.class_id) AS class_name,
	year_id::text,
	(SELECT y.name FROM academic_years y WHERE y.tenant_id = online_registrations.tenant_id AND y.id = online_registrations.year_id) AS year_name,
	status, consent_given, submitted_at, updated_at`

func scan(r resource.Scanner) (Registration, error) {
	var g Registration
	err := r.Scan(&g.ID, &g.Reference, &g.FirstName, &g.LastName, &g.FullName, &g.DateOfBirth, &g.Gender, &g.GuardianName, &g.GuardianPhone,
		&g.ClassID, &g.ClassName, &g.YearID, &g.YearName, &g.Status, &g.ConsentGiven, &g.SubmittedAt, &g.UpdatedAt)
	return g, err
}

var phoneRE = regexp.MustCompile(`^[0-9+() -]{7,20}$`)

// Normalise trims and validates one submission on its own, as of now.
func Normalise(in Input) (Input, error) { return normalise(in, time.Now()) }

func normalise(in Input, now time.Time) (Input, error) {
	var errs crud.FieldErrors
	in.FirstName, in.GuardianName, in.GuardianPhone = strings.TrimSpace(in.FirstName), strings.TrimSpace(in.GuardianName), strings.TrimSpace(in.GuardianPhone)
	in.DateOfBirth, in.ClassID, in.YearID = strings.TrimSpace(in.DateOfBirth), strings.TrimSpace(in.ClassID), strings.TrimSpace(in.YearID)
	in.LastName, in.Gender = crud.TrimPtr(in.LastName), crud.TrimPtr(in.Gender)
	if in.Gender != nil {
		g := strings.ToLower(*in.Gender)
		in.Gender = &g
		errs.Choice("gender", g, students.Genders...)
	}
	errs.Required("firstName", "a first name", in.FirstName, 100)
	errs.Optional("lastName", "last name", in.LastName, 100)
	errs.Required("guardianName", "a guardian's name", in.GuardianName, 150)
	if !phoneRE.MatchString(in.GuardianPhone) {
		errs.Add("guardianPhone", "invalid", "Enter a phone number of 7 to 20 digits; it may include +, spaces, brackets or hyphens.")
	}
	if !in.ConsentGiven {
		errs.Add("consentGiven", "required", "The guardian must agree to the school keeping these details.")
	}
	day := now.UTC().Truncate(24 * time.Hour)
	if dob, err := time.Parse(crud.DateLayout, in.DateOfBirth); err != nil {
		errs.Add("dateOfBirth", "invalid_date", "Enter the date of birth as YYYY-MM-DD.")
	} else if dob.After(day) {
		errs.Add("dateOfBirth", "in_future", "The date of birth cannot be in the future.")
	} else if dob.Before(day.AddDate(-students.MaxAgeYears, 0, 0)) {
		errs.Add("dateOfBirth", "too_old", "A child cannot be more than 30 years old. Check the year.")
	}
	for _, r := range []struct{ field, v string }{{"classId", in.ClassID}, {"yearId", in.YearID}} {
		if !refs.IsUUID(r.v) {
			errs.Add(r.field, "invalid", "Choose a valid value.")
		}
	}
	return in, errs.OrNil()
}

// auditView keeps ids and the status only: never the child's or the guardian's details.
func auditView(g Registration) any {
	return map[string]any{"id": g.ID, "reference": g.Reference, "classId": g.ClassID, "yearId": g.YearID, "status": g.Status}
}

var spec = resource.Spec[Registration, Input]{
	Table: "online_registrations", Action: "online_registrations", ResourceType: "online_registration",
	Columns: columns, Scan: scan, ID: func(g Registration) string { return g.ID },
	WriteColumns: []string{"first_name", "last_name", "date_of_birth", "gender", "guardian_name", "guardian_phone", "class_id", "year_id", "consent_given", "consent_at"},
	Args: func(in Input) []any {
		return []any{in.FirstName, in.LastName, in.DateOfBirth, in.Gender, in.GuardianName, in.GuardianPhone, in.ClassID, in.YearID, in.ConsentGiven, time.Now()}
	},
	SearchColumns: []string{"reference", "concat_ws(' ', first_name, last_name)", "guardian_name", "guardian_phone"},
	Sorts:         SortKeys, DefaultSort: DefaultSort, Normalise: Normalise, AuditView: auditView,
	ReadFields: []string{"first_name", "last_name", "date_of_birth", "guardian_name", "guardian_phone"},
	Check: func(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
		var fe crud.FieldErrors
		for _, r := range []struct{ field, table, id string }{{"classId", "classes", in.ClassID}, {"yearId", "academic_years", in.YearID}} {
			if err := refs.Live(ctx, tx, &fe, r.field, r.table, r.id); err != nil {
				return err
			}
		}
		return fe.OrNil()
	},
}

// Service reads online registrations and changes their status.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Registration, Input] {
	return resource.Store[Registration, Input]{DB: s.DB, Spec: spec}
}

func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"status", f.Status}, {"class_id::text", f.ClassID}, {"year_id::text", f.YearID}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return conds
}

// ListAudited returns one page; the read is audited with the paging and filters, never the search text.
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Registration], error) {
	return s.store().ListAudited(ctx, a, map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "",
		"status": f.Status, "classId": f.ClassID, "yearId": f.YearID}, q, filterConds(f)...)
}

// View returns one registration; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Registration, error) {
	return s.store().View(ctx, a, id)
}

// Get returns one registration without an audit row (internal use and tests).
func (s Service) Get(ctx context.Context, id string) (Registration, error) {
	return s.store().Get(ctx, id)
}

// Submit records an application. The caller (a future public endpoint) must have rate limited and resolved the
// institute; Submit validates everything again.
func (s Service) Submit(ctx context.Context, a audit.Actor, in Input) (Registration, error) {
	return s.store().Create(ctx, a, in)
}

// SetStatus moves an application to a status. Which moves are allowed is a school rule not yet decided, so any listed
// status is accepted; the audit row records the old and new status.
func (s Service) SetStatus(ctx context.Context, a audit.Actor, id, status string) (Registration, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	var fe crud.FieldErrors
	fe.Choice("status", status, Statuses...)
	if err := fe.OrNil(); err != nil {
		return Registration{}, err
	}
	var after Registration
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM online_registrations WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if after, err = scan(tx.QueryRow(ctx, `UPDATE online_registrations SET status = $2, updated_by = NULLIF($3, '')::uuid WHERE id::text = $1 RETURNING `+columns, id, status, a.UserID)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "online_registrations.status", ResourceType: "online_registration", ResourceID: id, Before: auditView(before), After: auditView(after)})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Registration{}, ErrNotFound
	}
	return after, err
}
