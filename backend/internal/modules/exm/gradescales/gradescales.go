// Package gradescales implements EXM-07 Grade Scales: grading scales a school defines for itself (a 9-point scale for
// the senior classes, a 5-point scale for the primary ones), so no board's rules are built in. The bands of a scale
// are in package gradebands. Examination types and examinations name the scale they use (founder answer A-30 e); a
// scale in use cannot be deleted.
package gradescales

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the scale does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Scale is a grade scale as the API shows it.
type Scale struct {
	ID          string    `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	BandCount   int       `json:"bandCount"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Name  string
	Description *string
	Status      string
}

// Filter narrows a list.
type Filter struct{ Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "createdAt": "created_at"}

// DefaultSort lists by name.
const DefaultSort = "name"

const columns = `id::text, code, name, description,
	(SELECT count(*)::int FROM grade_scale_bands b WHERE b.tenant_id = grade_scales.tenant_id AND b.scale_id = grade_scales.id AND b.deleted_at IS NULL) AS band_count,
	status, created_at, updated_at`

func scan(r resource.Scanner) (Scale, error) {
	var s Scale
	err := r.Scan(&s.ID, &s.Code, &s.Name, &s.Description, &s.BandCount, &s.Status, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name, in.Description = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Scale, Input]{
	Table: "grade_scales", Action: "grade_scales", ResourceType: "grade_scale",
	Columns: columns, Scan: scan, ID: func(s Scale) string { return s.ID },
	WriteColumns:  []string{"code", "name", "description", "status"},
	Args:          func(in Input) []any { return []any{in.Code, in.Name, in.Description, in.Status} },
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// a scale a live examination type or examination uses cannot be deleted. The row lock makes a concurrent Choose
	// (which holds a share lock on the scale) either finish first and be counted, or wait and then find the scale gone.
	// The bands belong to the scale and go with it, in the same transaction as the scale's audited delete.
	BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM grade_scales WHERE id::text = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM examination_types WHERE grade_scale_id::text = $1 AND deleted_at IS NULL)
			+ (SELECT count(*) FROM examinations WHERE grade_scale_id::text = $1 AND deleted_at IS NULL)`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return resource.InUseError{Message: "Examination types or examinations use this grade scale. Choose another scale for them or make this one inactive."}
		}
		_, err := tx.Exec(ctx, `UPDATE grade_scale_bands SET deleted_at = now() WHERE scale_id::text = $1 AND deleted_at IS NULL`, id)
		return err
	},
	Constraints: map[string]crud.FieldError{
		"grade_scales_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another grade scale already uses this code."},
	},
}

// Service reads and writes grade scales.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Scale, Input] {
	return resource.Store[Scale, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of scales.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Scale], error) {
	var conds []resource.Cond
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one scale.
func (s Service) Get(ctx context.Context, id string) (Scale, error) { return s.store().Get(ctx, id) }

// Create adds a scale.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Scale, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a scale's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Scale, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a scale and its bands.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}

// Choose checks a grade scale chosen for a row of table (examination_types or examinations; id is "" on create): it
// must exist and be active, except that a row keeps the scale it already has after that scale was made inactive. It
// takes a share lock on the scale so the scale cannot be deleted before the caller's transaction ends.
func Choose(ctx context.Context, tx pgx.Tx, fe *crud.FieldErrors, field, scaleID, table, id string) error {
	if table != "examination_types" && table != "examinations" {
		return errors.New("gradescales: Choose on an unknown table " + table)
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM grade_scales WHERE id::text = $1 AND deleted_at IS NULL FOR SHARE`, scaleID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		fe.Add(field, "not_found", "This grade scale does not exist.")
		return nil
	}
	if err != nil {
		return err
	}
	if status == "active" {
		return nil
	}
	if id != "" {
		var keeps bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id::text = $1 AND grade_scale_id::text = $2)`, id, scaleID).Scan(&keeps); err != nil {
			return err
		}
		if keeps {
			return nil
		}
	}
	fe.Add(field, "inactive", "This grade scale is inactive. Choose an active one.")
	return nil
}
