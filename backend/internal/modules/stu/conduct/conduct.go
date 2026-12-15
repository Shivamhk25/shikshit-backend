// Package conduct implements merit and misconduct records on a student (STU-06).
package conduct

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the record does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Kinds and Severities are the allowed values.
var (
	Kinds      = []string{"merit", "misconduct"}
	Severities = []string{"minor", "moderate", "major"}
)

// Record is a conduct record as the API shows it.
type Record struct {
	ID               string    `json:"id"`
	StudentID        string    `json:"studentId"`
	RegistrationCode string    `json:"registrationCode"`
	StudentName      string    `json:"studentName"`
	Kind             string    `json:"kind"`
	Category         *string   `json:"category"`
	Severity         string    `json:"severity"`
	HappenedOn       string    `json:"happenedOn"`
	Description      *string   `json:"description"`
	ActionTaken      *string   `json:"actionTaken"`
	FamilyInformed   bool      `json:"familyInformed"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	StudentID      string
	Kind           string
	Category       *string
	Severity       string
	HappenedOn     string
	Description    *string
	ActionTaken    *string
	FamilyInformed bool
}

// Filter narrows a list.
type Filter struct{ StudentID, Kind, Severity string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"studentName": "student_name", "kind": "kind", "severity": "severity", "happenedOn": "happened_on", "createdAt": "created_at"}

// DefaultSort lists the newest incidents first.
const DefaultSort = "-happenedOn"

const t = "student_conduct_records"

func sub(col string) string {
	return "(SELECT " + col + " FROM students x WHERE x.tenant_id = " + t + ".tenant_id AND x.id = " + t + ".student_id)"
}

var columns = `id::text, student_id::text, ` + sub("x.registration_code") + ` AS registration_code,
	` + sub("btrim(x.first_name || ' ' || COALESCE(x.last_name, ''))") + ` AS student_name,
	kind, category, severity, to_char(happened_on, 'YYYY-MM-DD'), description, action_taken, family_informed, created_at, updated_at`

func scan(r resource.Scanner) (Record, error) {
	var c Record
	err := r.Scan(&c.ID, &c.StudentID, &c.RegistrationCode, &c.StudentName, &c.Kind, &c.Category, &c.Severity, &c.HappenedOn,
		&c.Description, &c.ActionTaken, &c.FamilyInformed, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// Normalise trims and validates one record, using today's date (India) for the rule that it cannot be in the future.
func Normalise(in Input) (Input, error) { return normalise(in, time.Now().In(ist)) }

// NormaliseAt is Normalise with "today" given, so the date rule can be tested at its edge.
func NormaliseAt(in Input, today time.Time) (Input, error) { return normalise(in, today) }

var ist = time.FixedZone("IST", 5*3600+1800)

func normalise(in Input, today time.Time) (Input, error) {
	var errs crud.FieldErrors
	in.StudentID, in.HappenedOn = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.HappenedOn)
	in.Kind, in.Severity = strings.ToLower(strings.TrimSpace(in.Kind)), strings.ToLower(strings.TrimSpace(in.Severity))
	in.Category, in.Description, in.ActionTaken = crud.TrimPtr(in.Category), crud.TrimPtr(in.Description), crud.TrimPtr(in.ActionTaken)
	refs.Require(&errs, "studentId", "a student", in.StudentID)
	errs.Choice("kind", in.Kind, Kinds...)
	errs.Choice("severity", in.Severity, Severities...)
	errs.Optional("category", "category", in.Category, 100)
	errs.Optional("description", "what happened", in.Description, 2000)
	errs.Optional("actionTaken", "action taken", in.ActionTaken, 1000)
	if d, err := time.Parse("2006-01-02", in.HappenedOn); err != nil {
		errs.Add("happenedOn", "invalid", "Enter the date as YYYY-MM-DD.")
	} else if d.After(time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)) {
		errs.Add("happenedOn", "in_future", "The date cannot be in the future.")
	}
	return in, errs.OrNil()
}

var spec = resource.Spec[Record, Input]{
	Table: t, Action: "student_conduct", ResourceType: "student_conduct_record",
	Columns: columns, Scan: scan, ID: func(c Record) string { return c.ID },
	WriteColumns: []string{"student_id", "kind", "category", "severity", "happened_on", "description", "action_taken", "family_informed"},
	Args: func(in Input) []any {
		return []any{in.StudentID, in.Kind, in.Category, in.Severity, in.HappenedOn, in.Description, in.ActionTaken, in.FamilyInformed}
	},
	SearchColumns: []string{sub("x.registration_code"), sub("x.first_name || ' ' || COALESCE(x.last_name, '')"), "category"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// The audit trail keeps only the ids and the classification, never the child's description, action or category.
	AuditView: func(c Record) any {
		return map[string]any{"id": c.ID, "studentId": c.StudentID, "kind": c.Kind, "severity": c.Severity, "happenedOn": c.HappenedOn, "familyInformed": c.FamilyInformed}
	},
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		var fe crud.FieldErrors
		if id != "" {
			// The row is already locked by the update; a record belongs to one student for its whole life.
			var current string
			if err := tx.QueryRow(ctx, `SELECT student_id::text FROM student_conduct_records WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&current); err != nil {
				return err
			}
			if current != in.StudentID {
				fe.Add("studentId", "immutable", "The student cannot be changed. Delete this record and add a new one.")
				return fe.OrNil()
			}
		}
		if err := refs.Live(ctx, tx, &fe, "studentId", "students", in.StudentID); err != nil {
			return err
		}
		return fe.OrNil()
	},
	Constraints: map[string]crud.FieldError{
		"student_conduct_records_tenant_id_student_id_fkey": {Field: "studentId", Code: "not_found", Message: "This student does not exist."},
	},
}

// Service reads and writes conduct records.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Record, Input] {
	return resource.Store[Record, Input]{DB: s.DB, Spec: spec}
}

func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"student_id::text", f.StudentID}, {"kind", f.Kind}, {"severity", f.Severity}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return conds
}

// ListAudited lists records for the API: the read is audited with the paging and filters, never the search text.
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Record], error) {
	return s.store().ListAudited(ctx, a, map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "studentId": f.StudentID, "kind": f.Kind, "severity": f.Severity}, q, filterConds(f)...)
}

// View returns one record; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Record, error) {
	return s.store().View(ctx, a, id)
}

// Create adds a record.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Record, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a record's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Record, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a record.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
