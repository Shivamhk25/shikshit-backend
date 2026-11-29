// Package studentconcessions implements FEE-03 Student Concessions: a concession type given to one student on some fee
// types, between two dates. The value is in the type's unit (paise when fixed, basis points when a percentage).
package studentconcessions

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feelinks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the concession does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

var link = feelinks.Link{Table: "student_concession_fee_types", OwnerCol: "concession_id", OwnerTable: "student_concessions"}

// Concession is a student concession as the API shows it.
type Concession struct {
	ID                 string             `json:"id"`
	StudentID          string             `json:"studentId"`
	StudentName        string             `json:"studentName"`
	RegistrationCode   string             `json:"registrationCode"`
	ConcessionTypeID   string             `json:"concessionTypeId"`
	ConcessionTypeCode string             `json:"concessionTypeCode"`
	ConcessionTypeName string             `json:"concessionTypeName"`
	ValueType          string             `json:"valueType"`
	Value              int                `json:"value"`
	EffectiveFrom      string             `json:"effectiveFrom"`
	EffectiveUntil     *string            `json:"effectiveUntil"`
	Note               *string            `json:"note"`
	FeeTypes           []feelinks.FeeType `json:"feeTypes"`
	Status             string             `json:"status"`
	CreatedAt          time.Time          `json:"createdAt"`
	UpdatedAt          time.Time          `json:"updatedAt"`
}

// Input is what create and replace accept. A nil Value takes the concession type's default.
type Input struct {
	StudentID, ConcessionTypeID, EffectiveFrom string
	Value                                      *int
	EffectiveUntil, Note                       *string
	FeeTypeIDs                                 []string
	Status                                     string
}

// Filter narrows a list.
type Filter struct{ StudentID, ConcessionTypeID, FeeTypeID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"studentName": "student_name", "effectiveFrom": "effective_from", "createdAt": "created_at"}

// DefaultSort lists by student.
const DefaultSort = "studentName"

const t = "student_concessions"

var columns = `id::text, student_id::text,
	(SELECT btrim(x.first_name || ' ' || COALESCE(x.last_name, '')) FROM students x WHERE x.tenant_id = ` + t + `.tenant_id AND x.id = ` + t + `.student_id) AS student_name,
	(SELECT x.registration_code FROM students x WHERE x.tenant_id = ` + t + `.tenant_id AND x.id = ` + t + `.student_id),
	concession_type_id::text,
	(SELECT c.code FROM concession_types c WHERE c.tenant_id = ` + t + `.tenant_id AND c.id = ` + t + `.concession_type_id),
	(SELECT c.name FROM concession_types c WHERE c.tenant_id = ` + t + `.tenant_id AND c.id = ` + t + `.concession_type_id),
	(SELECT c.value_type FROM concession_types c WHERE c.tenant_id = ` + t + `.tenant_id AND c.id = ` + t + `.concession_type_id),
	value, effective_from::text, effective_until::text, note, ` + link.Column() + `, status, created_at, updated_at`

func scan(r resource.Scanner) (Concession, error) {
	var c Concession
	var types []byte
	if err := r.Scan(&c.ID, &c.StudentID, &c.StudentName, &c.RegistrationCode, &c.ConcessionTypeID, &c.ConcessionTypeCode, &c.ConcessionTypeName, &c.ValueType,
		&c.Value, &c.EffectiveFrom, &c.EffectiveUntil, &c.Note, &types, &c.Status, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return c, err
	}
	var err error
	c.FeeTypes, err = feelinks.Decode(types)
	return c, err
}

// Normalise trims, defaults and validates one concession on its own.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.StudentID, in.ConcessionTypeID, in.EffectiveFrom = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.ConcessionTypeID), strings.TrimSpace(in.EffectiveFrom)
	in.EffectiveUntil, in.Note = crud.TrimPtr(in.EffectiveUntil), crud.TrimPtr(in.Note)
	if in.Status == "" {
		in.Status = "active"
	}
	if in.StudentID == "" {
		errs.Add("studentId", "required", "Choose a student.")
	}
	if in.ConcessionTypeID == "" {
		errs.Add("concessionTypeId", "required", "Choose a concession type.")
	}
	_, e1 := time.Parse("2006-01-02", in.EffectiveFrom)
	if e1 != nil {
		errs.Add("effectiveFrom", "invalid_date", "Enter the start date as YYYY-MM-DD.")
	}
	if in.EffectiveUntil != nil {
		if _, err := time.Parse("2006-01-02", *in.EffectiveUntil); err != nil {
			errs.Add("effectiveUntil", "invalid_date", "Enter the end date as YYYY-MM-DD.")
		} else if e1 == nil && *in.EffectiveUntil < in.EffectiveFrom {
			errs.Add("effectiveUntil", "before_start", "The end date cannot be before the start date.")
		}
	}
	if in.Value != nil && *in.Value <= 0 {
		errs.Add("value", "out_of_range", "The value must be more than zero.")
	}
	errs.Optional("note", "note", in.Note, 500)
	in.FeeTypeIDs = feelinks.Clean(&errs, in.FeeTypeIDs)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Concession, Input]{
	Table: t, Action: "student_concessions", ResourceType: "student_concession",
	Columns: columns, Scan: scan, ID: func(c Concession) string { return c.ID },
	WriteColumns: []string{"student_id", "concession_type_id", "value", "effective_from", "effective_until", "note", "status"},
	Args: func(in Input) []any {
		return []any{in.StudentID, in.ConcessionTypeID, in.Value, in.EffectiveFrom, in.EffectiveUntil, in.Note, in.Status}
	},
	SearchColumns: []string{
		"(SELECT x.registration_code FROM students x WHERE x.tenant_id = " + t + ".tenant_id AND x.id = " + t + ".student_id)",
		"(SELECT x.first_name || ' ' || COALESCE(x.last_name, '') FROM students x WHERE x.tenant_id = " + t + ".tenant_id AND x.id = " + t + ".student_id)",
	},
	Sorts: SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	AfterWrite: func(ctx context.Context, tx pgx.Tx, a audit.Actor, id string, in Input) error {
		if err := link.Replace(ctx, tx, id, in.FeeTypeIDs); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "student_concessions.fee_types", ResourceType: "student_concession", ResourceID: id, After: map[string]any{"feeTypeIds": in.FeeTypeIDs}})
	},
	Constraints: map[string]crud.FieldError{
		"student_concessions_tenant_id_student_id_fkey":         {Field: "studentId", Code: "not_found", Message: "This student does not exist."},
		"student_concessions_tenant_id_concession_type_id_fkey": {Field: "concessionTypeId", Code: "not_found", Message: "This concession type does not exist."},
		"student_concessions_dates_ck":                          {Field: "effectiveUntil", Code: "before_start", Message: "The end date cannot be before the start date."},
	},
}

// check makes sure the student and an active concession type exist, fills a missing value with the type's default and
// keeps a percentage at most 100%.
func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM students WHERE id::text = $1 AND deleted_at IS NULL`, in.StudentID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return crud.FieldErrors{{Field: "studentId", Code: "not_found", Message: "This student does not exist."}}
	}
	var vt, status string
	var def int
	var same bool
	err := tx.QueryRow(ctx, `SELECT value_type, default_value, status, EXISTS (SELECT 1 FROM student_concessions WHERE id::text = $2 AND concession_type_id = concession_types.id)
		FROM concession_types WHERE id::text = $1 AND deleted_at IS NULL`, in.ConcessionTypeID, id).Scan(&vt, &def, &status, &same)
	if errors.Is(err, pgx.ErrNoRows) {
		return crud.FieldErrors{{Field: "concessionTypeId", Code: "not_found", Message: "This concession type does not exist."}}
	}
	if err != nil {
		return err
	}
	if status != "active" && !same {
		return crud.FieldErrors{{Field: "concessionTypeId", Code: "inactive", Message: "This concession type is inactive."}}
	}
	// no value: the database takes the type's default (a trigger), which must then be above zero
	v := def
	if in.Value != nil {
		v = *in.Value
	} else if def <= 0 {
		return crud.FieldErrors{{Field: "value", Code: "required", Message: "This concession type has no default value. Enter one."}}
	}
	if vt == "percentage" && v > 10000 {
		return crud.FieldErrors{{Field: "value", Code: "out_of_range", Message: "A percentage cannot be more than 100% (10000 basis points)."}}
	}
	if vt == "fixed" && v > 1_000_000_000 {
		return crud.FieldErrors{{Field: "value", Code: "out_of_range", Message: "The amount is too large."}}
	}
	return link.Check(ctx, tx, id, in.FeeTypeIDs)
}

// Service reads and writes student concessions.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Concession, Input] {
	return resource.Store[Concession, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of concessions.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Concession], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"student_id::text", f.StudentID}, {"concession_type_id::text", f.ConcessionTypeID}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	if f.FeeTypeID != "" {
		conds = append(conds, resource.Cond{SQL: "EXISTS (SELECT 1 FROM student_concession_fee_types x WHERE x.concession_id = student_concessions.id AND x.fee_type_id::text = ?)", Args: []any{f.FeeTypeID}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one concession.
func (s Service) Get(ctx context.Context, id string) (Concession, error) {
	return s.store().Get(ctx, id)
}

// Create adds a concession with its fee types.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Concession, error) {
	out, err := s.store().Create(ctx, a, in)
	if err != nil {
		return out, err
	}
	return s.Get(ctx, out.ID)
}

// Update replaces a concession and its fee types.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Concession, error) {
	if _, err := s.store().Update(ctx, a, id, in); err != nil {
		return Concession{}, err
	}
	return s.Get(ctx, id)
}

// Delete soft-deletes a concession.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
