// Package certificatetemplates implements CRT-03 Certificate Templates: the wording of the certificates a school issues
// to students. The body is plain text with {{placeholders}} (package placeholders); it is never HTML.
package certificatetemplates

import (
	"context"
	"strings"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/crt/placeholders"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the template does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Template is a certificate template as the API shows it.
type Template struct {
	ID          string    `json:"id"`
	Code        string    `json:"code"`
	Title       string    `json:"title"`
	SignedBy    *string   `json:"signedBy"`
	PrintQr     bool      `json:"printQr"`
	Salutation  *string   `json:"salutation"`
	Description *string   `json:"description"`
	Body        string    `json:"body"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Title                       string
	SignedBy, Salutation, Description *string
	PrintQr                           bool
	Body, Status                      string
}

// Filter narrows a list.
type Filter struct{ Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "title": "title", "createdAt": "created_at"}

// DefaultSort lists by title.
const DefaultSort = "title"

const columns = `id::text, code, title, signed_by, print_qr, salutation, description, body, status, created_at, updated_at`

func scan(r resource.Scanner) (Template, error) {
	var t Template
	err := r.Scan(&t.ID, &t.Code, &t.Title, &t.SignedBy, &t.PrintQr, &t.Salutation, &t.Description, &t.Body, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

// Normalise trims, defaults and validates. The body may only use the placeholders in placeholders.Certificate.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Title = strings.TrimSpace(in.Code), strings.TrimSpace(in.Title)
	in.SignedBy, in.Salutation, in.Description = crud.TrimPtr(in.SignedBy), crud.TrimPtr(in.Salutation), crud.TrimPtr(in.Description)
	in.Body = strings.TrimSpace(strings.ReplaceAll(in.Body, "\r\n", "\n"))
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("title", "a title", in.Title, 150)
	errs.Optional("signedBy", "signed by", in.SignedBy, 100)
	errs.Optional("salutation", "salutation", in.Salutation, 200)
	errs.Optional("description", "description", in.Description, 500)
	errs.Required("body", "the certificate text", in.Body, 10000)
	if in.Body != "" {
		placeholders.Check(&errs, "body", in.Body, placeholders.Certificate)
	}
	if in.Salutation != nil {
		placeholders.Check(&errs, "salutation", *in.Salutation, placeholders.Certificate)
	}
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

var spec = resource.Spec[Template, Input]{
	Table: "certificate_templates", Action: "certificate_templates", ResourceType: "certificate_template",
	Columns: columns, Scan: scan, ID: func(t Template) string { return t.ID },
	WriteColumns: []string{"code", "title", "signed_by", "print_qr", "salutation", "description", "body", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Title, in.SignedBy, in.PrintQr, in.Salutation, in.Description, in.Body, in.Status}
	},
	SearchColumns: []string{"code", "title"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"certificate_templates_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another certificate template already uses this code."},
	},
}

// Service reads and writes certificate templates.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Template, Input] {
	return resource.Store[Template, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of templates.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Template], error) {
	var conds []resource.Cond
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one template.
func (s Service) Get(ctx context.Context, id string) (Template, error) { return s.store().Get(ctx, id) }

// Create adds a template.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Template, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a template's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Template, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a template.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}
