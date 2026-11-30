// Package printtemplates implements CRT-05 Print Templates: a school's settings for a document the product prints
// (title, small-print note, signatory, copies per page, footer, QR code). At most one active template per document
// kind is the default. Notes may use the tokens of their kind (placeholders.Tokens).
package printtemplates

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

// Template is a print template as the API shows it.
type Template struct {
	ID                  string    `json:"id"`
	Code                string    `json:"code"`
	DocumentKind        string    `json:"documentKind"`
	Title               string    `json:"title"`
	Note                *string   `json:"note"`
	NoteOnlyWhenApplies bool      `json:"noteOnlyWhenApplies"`
	SignedBy            *string   `json:"signedBy"`
	PerPage             int       `json:"perPage"`
	FooterNote          *string   `json:"footerNote"`
	Description         *string   `json:"description"`
	IsDefault           bool      `json:"isDefault"`
	PrintQr             bool      `json:"printQr"`
	Status              string    `json:"status"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, DocumentKind, Title               string
	Note, SignedBy, FooterNote, Description *string
	NoteOnlyWhenApplies, IsDefault, PrintQr bool
	PerPage                                 int
	Status                                  string
}

// Filter narrows a list.
type Filter struct {
	DocumentKind, Status string
	IsDefault            *bool
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "documentKind": "document_kind", "title": "title", "createdAt": "created_at"}

// DefaultSort groups by document kind.
const DefaultSort = "documentKind,title"

const columns = `id::text, code, document_kind, title, note, note_only_when_applies, signed_by, per_page, footer_note,
	description, is_default, print_qr, status, created_at, updated_at`

func scan(r resource.Scanner) (Template, error) {
	var t Template
	err := r.Scan(&t.ID, &t.Code, &t.DocumentKind, &t.Title, &t.Note, &t.NoteOnlyWhenApplies, &t.SignedBy, &t.PerPage, &t.FooterNote,
		&t.Description, &t.IsDefault, &t.PrintQr, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

// Normalise trims, defaults and validates. The note and the footer may only use the tokens of the document kind.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.DocumentKind, in.Title = strings.TrimSpace(in.Code), strings.TrimSpace(in.DocumentKind), strings.TrimSpace(in.Title)
	in.Note, in.SignedBy, in.FooterNote, in.Description = crud.TrimPtr(in.Note), crud.TrimPtr(in.SignedBy), crud.TrimPtr(in.FooterNote), crud.TrimPtr(in.Description)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Choice("documentKind", in.DocumentKind, placeholders.Kinds...)
	errs.Required("title", "a title", in.Title, 150)
	errs.Optional("note", "note", in.Note, 1000)
	errs.Optional("signedBy", "signed by", in.SignedBy, 100)
	errs.Range("perPage", "copies per page", in.PerPage, 1, 4)
	errs.Optional("footerNote", "footer note", in.FooterNote, 500)
	errs.Optional("description", "description", in.Description, 500)
	errs.Choice("status", in.Status, "active", "inactive")
	if tokens, ok := placeholders.Tokens[in.DocumentKind]; ok {
		if in.Note != nil {
			placeholders.Check(&errs, "note", *in.Note, tokens)
		}
		if in.FooterNote != nil {
			placeholders.Check(&errs, "footerNote", *in.FooterNote, tokens)
		}
	}
	if in.NoteOnlyWhenApplies && in.Note == nil {
		errs.Add("noteOnlyWhenApplies", "no_note", "Write the note first, or turn this off.")
	}
	if in.IsDefault && in.Status != "active" {
		errs.Add("isDefault", "inactive_default", "The default template must be active.")
	}
	return in, errs.OrNil()
}

var spec = resource.Spec[Template, Input]{
	Table: "print_templates", Action: "print_templates", ResourceType: "print_template",
	Columns: columns, Scan: scan, ID: func(t Template) string { return t.ID },
	WriteColumns: []string{"code", "document_kind", "title", "note", "note_only_when_applies", "signed_by", "per_page", "footer_note", "description", "is_default", "print_qr", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.DocumentKind, in.Title, in.Note, in.NoteOnlyWhenApplies, in.SignedBy, in.PerPage, in.FooterNote, in.Description, in.IsDefault, in.PrintQr, in.Status}
	},
	SearchColumns: []string{"code", "title"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Constraints: map[string]crud.FieldError{
		"print_templates_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another print template already uses this code."},
		"print_templates_one_default_uq": {Field: "isDefault", Code: "another_default", Message: "Another template is already the default for this document. Unset it first."},
	},
}

// Service reads and writes print templates.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Template, Input] {
	return resource.Store[Template, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of templates.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Template], error) {
	var conds []resource.Cond
	if f.DocumentKind != "" {
		conds = append(conds, resource.Cond{SQL: "document_kind = ?", Args: []any{f.DocumentKind}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	if f.IsDefault != nil {
		conds = append(conds, resource.Cond{SQL: "is_default = ?", Args: []any{*f.IsDefault}})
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
