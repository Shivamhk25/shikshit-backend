// Package reportcardtemplates implements CRT-04 Report Card Templates: how a school's report card looks (which blocks
// print, who signs, the grid headings), optionally for one class and for the academic terms it covers. Report cards
// (CRT-02, later) read these settings; nothing here decides marks, grades or results. Text is plain, never HTML.
package reportcardtemplates

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/crt/placeholders"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the template does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Signatory is one person who may sign a report card.
type Signatory struct{ Code, Label string }

// Signatories is the fixed list a template picks its signatures from, in the order the editor shows them. The
// database check on report_card_templates.signatures lists the same codes.
var Signatories = []Signatory{
	{"class_teacher", "Class teacher"},
	{"principal", "Principal"},
	{"parent", "Parent or guardian"},
	{"exam_controller", "Examination controller"},
}

// Template is a report card template as the API shows it.
type Template struct {
	ID                     string    `json:"id"`
	Code                   string    `json:"code"`
	Title                  string    `json:"title"`
	ClassID                *string   `json:"classId"`
	ClassCode              *string   `json:"classCode"`
	TermIds                []string  `json:"termIds"`
	TermCodes              []string  `json:"termCodes"`
	ShowAttendance         bool      `json:"showAttendance"`
	ShowGradeLegend        bool      `json:"showGradeLegend"`
	ShowStudentPhoto       bool      `json:"showStudentPhoto"`
	ShowBoardLogo          bool      `json:"showBoardLogo"`
	Signatures             []string  `json:"signatures"`
	ClassTeacherBlankLine  bool      `json:"classTeacherBlankLine"`
	PrintDigitalSignatures bool      `json:"printDigitalSignatures"`
	FooterNote             *string   `json:"footerNote"`
	Description            *string   `json:"description"`
	MarksHeading           *string   `json:"marksHeading"`
	CoScholasticHeading    *string   `json:"coScholasticHeading"`
	NonScholasticHeading   *string   `json:"nonScholasticHeading"`
	Status                 string    `json:"status"`
	CreatedAt              time.Time `json:"createdAt"`
	UpdatedAt              time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, Title                                                                      string
	ClassID                                                                          *string
	TermIds, Signatures                                                              []string
	ShowAttendance, ShowGradeLegend, ShowStudentPhoto, ShowBoardLogo                 bool
	ClassTeacherBlankLine, PrintDigitalSignatures                                    bool
	FooterNote, Description, MarksHeading, CoScholasticHeading, NonScholasticHeading *string
	Status                                                                           string
}

// Filter narrows a list.
type Filter struct{ ClassID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "title": "title", "classCode": "class_code", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

// The class code and the live terms are read with each row, so a deleted term drops out of every response.
const columns = `id::text, code, title, class_id::text,
	(SELECT c.code FROM classes c WHERE c.id = report_card_templates.class_id) AS class_code,
	ARRAY(SELECT t.id::text FROM academic_terms t WHERE t.id = ANY (report_card_templates.term_ids) AND t.deleted_at IS NULL ORDER BY t.start_date, t.code),
	ARRAY(SELECT t.code FROM academic_terms t WHERE t.id = ANY (report_card_templates.term_ids) AND t.deleted_at IS NULL ORDER BY t.start_date, t.code),
	show_attendance, show_grade_legend, show_student_photo, show_board_logo, signatures, class_teacher_blank_line,
	print_digital_signatures, footer_note, description, marks_heading, co_scholastic_heading, non_scholastic_heading,
	status, created_at, updated_at`

func scan(r resource.Scanner) (Template, error) {
	var t Template
	err := r.Scan(&t.ID, &t.Code, &t.Title, &t.ClassID, &t.ClassCode, &t.TermIds, &t.TermCodes,
		&t.ShowAttendance, &t.ShowGradeLegend, &t.ShowStudentPhoto, &t.ShowBoardLogo, &t.Signatures, &t.ClassTeacherBlankLine,
		&t.PrintDigitalSignatures, &t.FooterNote, &t.Description, &t.MarksHeading, &t.CoScholasticHeading, &t.NonScholasticHeading,
		&t.Status, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

// Normalise trims, defaults and validates. Text fields are plain: no HTML and no placeholders.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Title = strings.TrimSpace(in.Code), strings.TrimSpace(in.Title)
	in.ClassID = crud.TrimPtr(in.ClassID)
	in.FooterNote, in.Description = crud.TrimPtr(in.FooterNote), crud.TrimPtr(in.Description)
	in.MarksHeading, in.CoScholasticHeading, in.NonScholasticHeading = crud.TrimPtr(in.MarksHeading), crud.TrimPtr(in.CoScholasticHeading), crud.TrimPtr(in.NonScholasticHeading)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("title", "a title", in.Title, 150)
	if in.ClassID != nil {
		refs.Require(&errs, "classId", "a class", *in.ClassID)
	}
	in.TermIds = dedupe(in.TermIds)
	if len(in.TermIds) > 12 {
		errs.Add("termIds", "too_many", "Choose at most 12 terms.")
	}
	for _, id := range in.TermIds {
		if !refs.IsUUID(id) {
			errs.Add("termIds", "invalid", "Choose terms from the list.")
			break
		}
	}
	in.Signatures = dedupe(in.Signatures)
	if len(in.Signatures) > len(Signatories) {
		errs.Add("signatures", "too_many", "Choose each signer at most once.")
	}
	for _, code := range in.Signatures {
		if !isSignatory(code) {
			errs.Add("signatures", "invalid_choice", "Unknown signer "+code+". Choose from the list.")
			break
		}
	}
	if in.ClassTeacherBlankLine && !contains(in.Signatures, "class_teacher") {
		errs.Add("classTeacherBlankLine", "no_class_teacher", "Add the class teacher to the signatures first, or turn this off.")
	}
	for _, t := range []struct {
		field, label string
		v            *string
		max          int
	}{{"footerNote", "footer note", in.FooterNote, 500}, {"description", "description", in.Description, 500},
		{"marksHeading", "marks grid heading", in.MarksHeading, 100}, {"coScholasticHeading", "co-scholastic heading", in.CoScholasticHeading, 100},
		{"nonScholasticHeading", "non-scholastic heading", in.NonScholasticHeading, 100}} {
		errs.Optional(t.field, t.label, t.v, t.max)
		if t.v != nil {
			placeholders.Check(&errs, t.field, *t.v, nil)
		}
	}
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

// check runs in the write transaction: the class and every term are live records of this institute (row-level
// security hides other institutes' rows), and the terms belong to one academic year.
func check(ctx context.Context, tx pgx.Tx, _ string, in Input) error {
	var fe crud.FieldErrors
	if in.ClassID != nil {
		if err := refs.Live(ctx, tx, &fe, "classId", "classes", *in.ClassID); err != nil {
			return err
		}
	}
	if len(in.TermIds) > 0 {
		var found, years int
		if err := tx.QueryRow(ctx, `SELECT count(*), count(DISTINCT year_id) FROM academic_terms WHERE id::text = ANY ($1) AND deleted_at IS NULL`,
			in.TermIds).Scan(&found, &years); err != nil {
			return err
		}
		switch {
		case found != len(in.TermIds):
			fe.Add("termIds", "not_found", "One of these terms does not exist. Choose terms from the list.")
		case years > 1:
			fe.Add("termIds", "mixed_years", "Choose terms of one academic year.")
		}
	}
	return fe.OrNil()
}

var spec = resource.Spec[Template, Input]{
	Table: "report_card_templates", Action: "report_card_templates", ResourceType: "report_card_template",
	Columns: columns, Scan: scan, ID: func(t Template) string { return t.ID },
	WriteColumns: []string{"code", "title", "class_id", "term_ids", "show_attendance", "show_grade_legend", "show_student_photo", "show_board_logo",
		"signatures", "class_teacher_blank_line", "print_digital_signatures", "footer_note", "description", "marks_heading", "co_scholastic_heading",
		"non_scholastic_heading", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.Title, in.ClassID, nonNil(in.TermIds), in.ShowAttendance, in.ShowGradeLegend, in.ShowStudentPhoto, in.ShowBoardLogo,
			nonNil(in.Signatures), in.ClassTeacherBlankLine, in.PrintDigitalSignatures, in.FooterNote, in.Description, in.MarksHeading, in.CoScholasticHeading,
			in.NonScholasticHeading, in.Status}
	},
	SearchColumns: []string{"code", "title"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"report_card_templates_tenant_code_uq": {Field: "code", Code: "duplicate", Message: "Another report card template already uses this code."},
		"report_card_templates_class_fk":       {Field: "classId", Code: "not_found", Message: "This class does not exist."},
	},
}

// Service reads and writes report card templates.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Template, Input] {
	return resource.Store[Template, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of templates. A class filter also returns the templates for every class.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Template], error) {
	var conds []resource.Cond
	if f.ClassID != "" {
		conds = append(conds, resource.Cond{SQL: "(class_id::text = ? OR class_id IS NULL)", Args: []any{f.ClassID}})
	}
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

// Copy creates a new template with every setting of template id, under a new code and, if given, a new title. The
// copy is audited as a create. It runs in one transaction, so the source cannot change half-way.
func (s Service) Copy(ctx context.Context, a audit.Actor, id, code string, title *string) (Template, error) {
	var out Template
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		src, err := s.store().GetIn(ctx, tx, id)
		if err != nil {
			return err
		}
		in := Input{Code: code, Title: src.Title, ClassID: src.ClassID, TermIds: src.TermIds, Signatures: src.Signatures,
			ShowAttendance: src.ShowAttendance, ShowGradeLegend: src.ShowGradeLegend, ShowStudentPhoto: src.ShowStudentPhoto, ShowBoardLogo: src.ShowBoardLogo,
			ClassTeacherBlankLine: src.ClassTeacherBlankLine, PrintDigitalSignatures: src.PrintDigitalSignatures, FooterNote: src.FooterNote,
			Description: src.Description, MarksHeading: src.MarksHeading, CoScholasticHeading: src.CoScholasticHeading,
			NonScholasticHeading: src.NonScholasticHeading, Status: src.Status}
		if title != nil && strings.TrimSpace(*title) != "" {
			in.Title = *title
		}
		out, err = s.store().CreateIn(ctx, tx, a, in)
		return err
	})
	return out, err
}

func isSignatory(code string) bool {
	for _, s := range Signatories {
		if s.Code == code {
			return true
		}
	}
	return false
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// dedupe trims each value, drops blanks and repeats, and keeps the first-seen order.
func dedupe(xs []string) []string {
	out := []string{}
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" && !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func nonNil(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}
