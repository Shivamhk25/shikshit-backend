// Package attendancestatuses implements ATT-08 Attendance Statuses: the marks a school uses on its registers.
package attendancestatuses

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the status does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Categories are what reports count a status as.
var Categories = []string{"present", "absent", "late", "excused", "half_day", "holiday"}

// Status is an attendance status as the API shows it.
type Status struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	Name         string    `json:"name"`
	ShortName    *string   `json:"shortName"`
	Category     string    `json:"category"`
	Color        string    `json:"color"`
	IsDefault    bool      `json:"isDefault"`
	DisplayOrder int       `json:"displayOrder"`
	Description  *string   `json:"description"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code         string
	Name         string
	ShortName    *string
	Category     string
	Color        string
	IsDefault    bool
	DisplayOrder int
	Description  *string
	Status       string
}

// Filter narrows a list.
type Filter struct{ Category, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "name": "name", "category": "category", "displayOrder": "display_order", "createdAt": "created_at"}

// DefaultSort follows the school's own order.
const DefaultSort = "displayOrder,name"

const columns = `id::text, code, name, short_name, category, color, is_default, display_order, description, status, created_at, updated_at`

func scan(r resource.Scanner) (Status, error) {
	var s Status
	err := r.Scan(&s.ID, &s.Code, &s.Name, &s.ShortName, &s.Category, &s.Color, &s.IsDefault, &s.DisplayOrder, &s.Description, &s.Status, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

var colorRE = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name, in.Color = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name), strings.TrimSpace(in.Color)
	in.ShortName, in.Description = crud.TrimPtr(in.ShortName), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("name", "a name", in.Name, 100)
	errs.Optional("shortName", "short name", in.ShortName, 20)
	errs.Choice("category", in.Category, Categories...)
	if !colorRE.MatchString(in.Color) {
		errs.Add("color", "invalid_color", "Use a colour like #2E7D32.")
	}
	errs.Range("displayOrder", "display order", in.DisplayOrder, 0, 100000)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	if in.IsDefault && in.Status != "active" {
		errs.Add("isDefault", "inactive_default", "The default status must be active.")
	}
	return in, errs.OrNil()
}

var spec = resource.Spec[Status, Input]{
	Table: "attendance_statuses", Action: "attendance_statuses", ResourceType: "attendance_status",
	Columns: columns, Scan: scan, ID: func(s Status) string { return s.ID },
	WriteColumns: []string{"code", "name", "short_name", "category", "color", "is_default", "display_order", "description", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Name, in.ShortName, in.Category, in.Color, in.IsDefault, in.DisplayOrder, in.Description, in.Status}
	},
	SearchColumns: []string{"code", "name", "short_name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"attendance_statuses_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another status already uses this code."},
		"attendance_statuses_one_default_uq": {Field: "isDefault", Code: "another_default", Message: "Another status is already the default. Unset it first."},
	},
}

// Service reads and writes attendance statuses.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Status, Input] {
	return resource.Store[Status, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of statuses.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Status], error) {
	var conds []resource.Cond
	if f.Category != "" {
		conds = append(conds, resource.Cond{SQL: "category = ?", Args: []any{f.Category}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one status.
func (s Service) Get(ctx context.Context, id string) (Status, error) { return s.store().Get(ctx, id) }

// Create adds a status.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Status, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a status's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Status, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a status.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
