// Package examinationtypes implements EXM-10 Examination Types: the kinds of examination a school holds (Unit test,
// Half-yearly, Annual) and the weightage of each in a final result, in basis points. A type may name the grade scale
// its examinations use unless an examination names its own (founder answer A-30 e).
package examinationtypes

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/gradescales"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the examination type does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxWeightage is 100% in basis points.
const MaxWeightage = 10000

// ExaminationType is an examination type as the API shows it. Weightage is in basis points (25% = 2500).
type ExaminationType struct {
	ID             string    `json:"id"`
	Code           string    `json:"code"`
	Name           string    `json:"name"`
	Weightage      int       `json:"weightage"`
	GradeScaleID   *string   `json:"gradeScaleId"`
	GradeScaleCode *string   `json:"gradeScaleCode"`
	GradeScaleName *string   `json:"gradeScaleName"`
	Description    *string   `json:"description"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name   string
	Weightage    int
	GradeScaleID *string
	Description  *string
	Status       string
}

// Filter narrows a list.
type Filter struct{ Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "weightage": "weightage", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

func scale(col string) string {
	return `(SELECT g.` + col + ` FROM grade_scales g WHERE g.tenant_id = examination_types.tenant_id AND g.id = examination_types.grade_scale_id)`
}

var columns = `id::text, code, name, weightage, grade_scale_id::text, ` + scale("code") + `, ` + scale("name") + `, description, status, created_at, updated_at`

func scan(r resource.Scanner) (ExaminationType, error) {
	var e ExaminationType
	err := r.Scan(&e.ID, &e.Code, &e.Name, &e.Weightage, &e.GradeScaleID, &e.GradeScaleCode, &e.GradeScaleName, &e.Description, &e.Status, &e.CreatedAt, &e.UpdatedAt)
	return e, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name, in.Description = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name), crud.TrimPtr(in.Description)
	in.GradeScaleID = crud.TrimPtr(in.GradeScaleID)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Range("weightage", "weightage", in.Weightage, 0, MaxWeightage)
	if in.GradeScaleID != nil && !refs.IsUUID(*in.GradeScaleID) {
		errs.Add("gradeScaleId", "invalid", "This is not a valid id.")
	}
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[ExaminationType, Input]{
	Table: "examination_types", Action: "examination_types", ResourceType: "examination_type",
	Columns: columns, Scan: scan, ID: func(e ExaminationType) string { return e.ID },
	WriteColumns: []string{"code", "name", "weightage", "grade_scale_id", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.Weightage, in.GradeScaleID, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// a new scale must be active; the one the type already has may stay after it was made inactive
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		var fe crud.FieldErrors
		if in.GradeScaleID != nil {
			if err := gradescales.Choose(ctx, tx, &fe, "gradeScaleId", *in.GradeScaleID, "examination_types", id); err != nil {
				return err
			}
		}
		return fe.OrNil()
	},
	// a type still used by a live examination cannot be deleted; make it inactive instead
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM examinations WHERE examination_type_id::text = $1 AND deleted_at IS NULL`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return resource.InUseError{Message: "Examinations still use this type. Move them or make the type inactive."}
		}
		return nil
	},
	Constraints: map[string]crud.FieldError{
		"examination_types_tenant_code_uq":   {Field: "code", Code: "duplicate", Message: "Another examination type already uses this code."},
		"examination_types_grade_scale_fkey": {Field: "gradeScaleId", Code: "not_found", Message: "This grade scale does not exist."},
	},
}

// Service reads and writes examination types.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[ExaminationType, Input] {
	return resource.Store[ExaminationType, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of examination types.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[ExaminationType], error) {
	var conds []resource.Cond
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one examination type.
func (s Service) Get(ctx context.Context, id string) (ExaminationType, error) {
	return s.store().Get(ctx, id)
}

// Create adds an examination type.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (ExaminationType, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an examination type's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (ExaminationType, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an examination type that no examination uses.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
