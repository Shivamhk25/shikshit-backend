// Package entityconfigs implements TEN-02 Entity Configs: small institute-specific option lists (houses, leave
// reasons and so on). Each entry belongs to one config type from a fixed set.
package entityconfigs

import (
	"context"
	"strings"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the entry does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Types are the config types an institute can keep lists for.
var Types = []string{"house", "leave_reason", "visit_purpose", "document_kind", "complaint_type"}

// Config is one entry as the API shows it.
type Config struct {
	ID          string    `json:"id"`
	ConfigType  string    `json:"configType"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	SortOrder   int       `json:"sortOrder"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	ConfigType  string
	Code        string
	Name        string
	Description *string
	SortOrder   int
	Status      string
}

// Filter narrows a list.
type Filter struct{ ConfigType, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"configType": "config_type", "code": "lower(code)", "name": "name", "sortOrder": "sort_order", "createdAt": "created_at"}

// DefaultSort groups by type, then follows the school's own order.
const DefaultSort = "configType,sortOrder,name"

const columns = `id::text, config_type, code, name, description, sort_order, status, created_at, updated_at`

func scan(r resource.Scanner) (Config, error) {
	var c Config
	err := r.Scan(&c.ID, &c.ConfigType, &c.Code, &c.Name, &c.Description, &c.SortOrder, &c.Status, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Name = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name)
	in.Description = crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Choice("configType", in.ConfigType, Types...)
	errs.Required("code", "a code", in.Code, 30)
	errs.Required("name", "a name", in.Name, 100)
	errs.Range("sortOrder", "sort order", in.SortOrder, 0, 100000)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Config, Input]{
	Table: "entity_configs", Action: "entity_configs", ResourceType: "entity_config",
	Columns: columns, Scan: scan, ID: func(c Config) string { return c.ID },
	WriteColumns: []string{"config_type", "code", "name", "description", "sort_order", "status"},
	Args: func(in Input) []any {
		return []any{in.ConfigType, in.Code, in.Name, in.Description, in.SortOrder, in.Status}
	},
	SearchColumns: []string{"code", "name"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"entity_configs_tenant_type_code_uq": {Field: "code", Code: "duplicate", Message: "Another entry of this type already uses this code."},
	},
}

// Service reads and writes entity configs.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Config, Input] {
	return resource.Store[Config, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of entries.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Config], error) {
	var conds []resource.Cond
	if f.ConfigType != "" {
		conds = append(conds, resource.Cond{SQL: "config_type = ?", Args: []any{f.ConfigType}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one entry.
func (s Service) Get(ctx context.Context, id string) (Config, error) { return s.store().Get(ctx, id) }

// Create adds an entry.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Config, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an entry's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Config, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an entry.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
