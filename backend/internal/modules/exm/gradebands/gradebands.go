// Package gradebands implements the bands of EXM-07 Grade Scales: each band gives a grade label to a range of
// percentages, in basis points (91% = 9100), both ends included, with an optional grade point. The bands of one
// scale never overlap.
package gradebands

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the band does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxPercent is 100% in basis points.
const MaxPercent = 10000

// Band is a grade scale band as the API shows it. Percentages are basis points.
type Band struct {
	ID         string    `json:"id"`
	ScaleID    string    `json:"scaleId"`
	ScaleName  string    `json:"scaleName"`
	Grade      string    `json:"grade"`
	MinPercent int       `json:"minPercent"`
	MaxPercent int       `json:"maxPercent"`
	GradePoint *float64  `json:"gradePoint"`
	Color      *string   `json:"color"`
	Remarks    *string   `json:"remarks"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	ScaleID, Grade         string
	MinPercent, MaxPercent int
	GradePoint             *float64
	Color, Remarks         *string
}

// Filter narrows a list.
type Filter struct{ ScaleID string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"grade": "lower(grade)", "minPercent": "min_percent", "maxPercent": "max_percent", "gradePoint": "grade_point", "createdAt": "created_at"}

// DefaultSort lists the highest band first, as a report card shows them.
const DefaultSort = "-minPercent"

const columns = `id::text, scale_id::text,
	(SELECT s.name FROM grade_scales s WHERE s.tenant_id = grade_scale_bands.tenant_id AND s.id = grade_scale_bands.scale_id) AS scale_name,
	grade, min_percent, max_percent, grade_point::float8, color, remarks, created_at, updated_at`

func scan(r resource.Scanner) (Band, error) {
	var b Band
	err := r.Scan(&b.ID, &b.ScaleID, &b.ScaleName, &b.Grade, &b.MinPercent, &b.MaxPercent, &b.GradePoint, &b.Color, &b.Remarks, &b.CreatedAt, &b.UpdatedAt)
	return b, err
}

var colorRE = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// Normalise trims and validates one band on its own; the scale and the overlap with other bands are checked in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.ScaleID, in.Grade = strings.TrimSpace(in.ScaleID), strings.TrimSpace(in.Grade)
	in.Color, in.Remarks = crud.TrimPtr(in.Color), crud.TrimPtr(in.Remarks)
	refs.Require(&errs, "scaleId", "a grade scale", in.ScaleID)
	errs.Required("grade", "a grade", in.Grade, 20)
	errs.Range("minPercent", "the lowest percentage", in.MinPercent, 0, MaxPercent)
	errs.Range("maxPercent", "the highest percentage", in.MaxPercent, 0, MaxPercent)
	if in.MaxPercent < in.MinPercent {
		errs.Add("maxPercent", "below_min", "The highest percentage cannot be below the lowest.")
	}
	if in.GradePoint != nil {
		g := *in.GradePoint
		if math.IsNaN(g) || g < 0 || g > 100 {
			errs.Add("gradePoint", "out_of_range", "Grade point must be between 0 and 100.")
		} else if c := g * 100; math.Abs(c-math.Round(c)) > 1e-6 {
			errs.Add("gradePoint", "too_precise", "Grade point can have at most two decimals.")
		} else {
			r := math.Round(c) / 100
			in.GradePoint = &r
		}
	}
	if in.Color != nil && !colorRE.MatchString(*in.Color) {
		errs.Add("color", "invalid_color", "Use a colour like #2E7D32.")
	}
	errs.Optional("remarks", "remarks", in.Remarks, 200)
	return in, errs.OrNil()
}

// percent shows basis points as a percentage, 9100 -> "91.00%".
func percent(bp int) string { return fmt.Sprintf("%d.%02d%%", bp/100, bp%100) }

// check makes sure the scale exists and that the band does not overlap another band of the same scale. Writes to one
// scale's bands are serialised by a transaction lock, so two overlapping bands cannot be saved at the same time.
func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('grade_scale_bands:' || $1))`, in.ScaleID); err != nil {
		return err
	}
	var fe crud.FieldErrors
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM grade_scales WHERE id::text = $1 AND deleted_at IS NULL`, in.ScaleID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		fe.Add("scaleId", "not_found", "This grade scale does not exist.")
		return fe
	}
	var grade string
	var lo, hi int
	err := tx.QueryRow(ctx, `SELECT grade, min_percent, max_percent FROM grade_scale_bands
		WHERE deleted_at IS NULL AND scale_id::text = $1 AND ($2 = '' OR id::text <> $2)
		AND int4range(min_percent, max_percent, '[]') && int4range($3, $4, '[]')
		ORDER BY min_percent LIMIT 1`, in.ScaleID, id, in.MinPercent, in.MaxPercent).Scan(&grade, &lo, &hi)
	if err == nil {
		fe.Add("minPercent", "overlaps_band", fmt.Sprintf("These percentages overlap grade %s (%s to %s) of this scale.", grade, percent(lo), percent(hi)))
		return fe
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

var spec = resource.Spec[Band, Input]{
	Table: "grade_scale_bands", Action: "grade_scale_bands", ResourceType: "grade_scale_band",
	Columns: columns, Scan: scan, ID: func(b Band) string { return b.ID },
	WriteColumns: []string{"scale_id", "grade", "min_percent", "max_percent", "grade_point", "color", "remarks"},
	Args: func(in Input) []any {
		return []any{in.ScaleID, in.Grade, in.MinPercent, in.MaxPercent, in.GradePoint, in.Color, in.Remarks}
	},
	SearchColumns: []string{"grade", "remarks"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"grade_scale_bands_grade_uq":                {Field: "grade", Code: "duplicate", Message: "Another band of this scale already uses this grade."},
		"grade_scale_bands_tenant_id_scale_id_fkey": {Field: "scaleId", Code: "not_found", Message: "This grade scale does not exist."},
	},
}

// Service reads and writes grade scale bands.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Band, Input] {
	return resource.Store[Band, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of bands, optionally of one scale.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Band], error) {
	var conds []resource.Cond
	if f.ScaleID != "" {
		conds = append(conds, resource.Cond{SQL: "scale_id::text = ?", Args: []any{f.ScaleID}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one band.
func (s Service) Get(ctx context.Context, id string) (Band, error) { return s.store().Get(ctx, id) }

// Create adds a band.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Band, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a band's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Band, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a band.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
