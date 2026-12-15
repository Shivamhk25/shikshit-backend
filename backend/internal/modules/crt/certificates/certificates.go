// Package certificates implements CRT-01 Certificates: a school issues a certificate to a student from a certificate
// template (CRT-03).
//
// Issuing is one transaction. It renders the template's {{placeholders}} with the student's data, gives the next
// certificate number of the institute (CRT-000012) and saves the rendered text. That text is a snapshot: editing the
// student or the template later never changes what was issued. An issued certificate cannot be edited or deleted. It can
// be printed (each print is recorded with its number of copies) and revoked with a reason; a revoked certificate cannot
// be printed or downloaded.
//
// A certificate holds a child's name, date of birth, class and parents' names, so every read is audited and only
// tenant-wide grants may use it. Certificates may show the APAAR ID and never a phone number or an email (founder answer A-37 e, recorded in shikshit-company PR #34, chore/approvals-exm-asg-trn).
package certificates

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/crt/placeholders"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the certificate does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Statuses of a certificate.
const (
	StatusIssued  = "issued"
	StatusRevoked = "revoked"
)

// MaxCopies is the most copies one print may record. Change it here if a school needs more.
const MaxCopies = 50

// ConflictError means the certificate is not in a state that allows this. The API answers 409 with Code as the code.
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "certificates: " + e.Message }

// StudentRef names who the certificate was issued to, as they were when it was issued.
type StudentRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Code string `json:"code"`
}

// TemplateRef names the template a certificate was issued from, as it was at the time.
type TemplateRef struct {
	ID    string `json:"id"`
	Code  string `json:"code"`
	Title string `json:"title"`
}

// Certificate is a row of the list: everything except the text.
type Certificate struct {
	ID            string      `json:"id"`
	Number        string      `json:"number"`
	Template      TemplateRef `json:"template"`
	Student       StudentRef  `json:"student"`
	IssuedOn      string      `json:"issuedOn"`
	Remarks       *string     `json:"remarks"`
	Status        string      `json:"status"`
	RevokedAt     *time.Time  `json:"revokedAt"`
	RevokeReason  *string     `json:"revokeReason"`
	PrintCount    int         `json:"printCount"`
	CopiesPrinted int         `json:"copiesPrinted"`
	LastPrintedAt *time.Time  `json:"lastPrintedAt"`
	CreatedAt     time.Time   `json:"createdAt"`
}

// Detail is one certificate with its saved text.
type Detail struct {
	Certificate
	Salutation *string `json:"salutation"`
	Body       string  `json:"body"`
	SignedBy   *string `json:"signedBy"`
}

// Input is what issuing accepts.
type Input struct {
	StudentID, TemplateID string
	IssuedOn, Remarks     *string
}

// Filter narrows a list.
type Filter struct{ Status, TemplateID, StudentID string }

// SortKeys are the sort keys clients may use. "number" is the order of issue.
var SortKeys = crud.Sorts{"number": "created_at", "certificate": "lower(template_title)", "student": "lower(student_name)", "code": "lower(student_code)", "issued": "issued_on", "printed": "print_count"}

// DefaultSort lists the newest first.
const DefaultSort = "-number"

const columns = `id::text, certificate_no, template_id::text, template_code, template_title, student_id::text, student_name, student_code,
	issued_on::text, remarks, status, revoked_at, revoke_reason, print_count, copies_printed, last_printed_at, created_at`

func scan(r resource.Scanner) (Certificate, error) {
	var c Certificate
	err := r.Scan(&c.ID, &c.Number, &c.Template.ID, &c.Template.Code, &c.Template.Title, &c.Student.ID, &c.Student.Name, &c.Student.Code,
		&c.IssuedOn, &c.Remarks, &c.Status, &c.RevokedAt, &c.RevokeReason, &c.PrintCount, &c.CopiesPrinted, &c.LastPrintedAt, &c.CreatedAt)
	return c, err
}

var spec = resource.Spec[Certificate, struct{}]{
	Table: "certificates", Action: "certificates", ResourceType: "certificate",
	Columns: columns, Scan: scan, ID: func(c Certificate) string { return c.ID },
	SearchColumns: []string{"certificate_no", "student_name", "student_code", "template_title"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
}

// Service issues, lists and changes certificates.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Certificate, struct{}] {
	return resource.Store[Certificate, struct{}]{DB: s.DB, Spec: spec}
}

var india = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// Today is the date in India, in the form the API uses.
func Today(now time.Time) string { return now.In(india).Format(crud.DateLayout) }

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// normalise trims and validates what needs no other record; today is passed in so the date rules are testable.
func normalise(in Input, today string) (Input, error) {
	var fe crud.FieldErrors
	in.StudentID, in.TemplateID = strings.TrimSpace(in.StudentID), strings.TrimSpace(in.TemplateID)
	in.IssuedOn, in.Remarks = crud.TrimPtr(in.IssuedOn), crud.TrimPtr(in.Remarks)
	for _, f := range []struct{ field, v, what string }{{"studentId", in.StudentID, "the student"}, {"templateId", in.TemplateID, "the certificate"}} {
		switch {
		case f.v == "":
			fe.Add(f.field, "required", "Choose "+f.what+".")
		case !uuidRE.MatchString(f.v):
			fe.Add(f.field, "invalid", "Choose "+f.what+" from the list.")
		}
	}
	if in.IssuedOn == nil {
		in.IssuedOn = &today
	}
	d, err := time.Parse(crud.DateLayout, *in.IssuedOn)
	switch {
	case err != nil:
		fe.Add("issuedOn", "invalid_date", "Enter the issue date as YYYY-MM-DD.")
	case *in.IssuedOn > today:
		fe.Add("issuedOn", "in_future", "The issue date cannot be in the future.")
	case d.Year() < 2000:
		fe.Add("issuedOn", "invalid_date", "Check the year of the issue date.")
	}
	fe.Optional("remarks", "remarks", in.Remarks, 500)
	return in, fe.OrNil()
}

// List returns one page. The read is audited with the paging and filters, never the search text (a child's name).
func (s Service) List(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Certificate], error) {
	var conds []resource.Cond
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	if f.TemplateID != "" {
		conds = append(conds, resource.Cond{SQL: "template_id = ?::uuid", Args: []any{f.TemplateID}})
	}
	if f.StudentID != "" {
		conds = append(conds, resource.Cond{SQL: "student_id = ?::uuid", Args: []any{f.StudentID}})
	}
	return s.store().ListAudited(ctx, a, map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "status": f.Status,
		"templateId": f.TemplateID, "studentId": f.StudentID}, q, conds...)
}

// detailIn reads the certificate with its text inside tx.
func (s Service) detailIn(ctx context.Context, tx pgx.Tx, id string) (Detail, error) {
	c, err := s.store().GetIn(ctx, tx, id)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Certificate: c}
	err = tx.QueryRow(ctx, `SELECT salutation, body, signed_by FROM certificates WHERE id::text = $1`, id).Scan(&d.Salutation, &d.Body, &d.SignedBy)
	return d, err
}

// View returns one certificate with its text; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Detail, error) {
	var d Detail
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		if d, err = s.detailIn(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "certificates.view", ResourceType: "certificate", ResourceID: id})
	})
	return d, err
}

// Document is what the PDF needs: the saved text and the school's name.
type Document struct {
	Detail
	SchoolName string
}

// Document returns the certificate for printing or download. A revoked certificate has none (409 "revoked"). The read
// is audited as "certificates.pdf".
func (s Service) Document(ctx context.Context, a audit.Actor, id string) (Document, error) {
	var doc Document
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) (err error) {
		// Hold the row while the status is read, so a download cannot race a revoke.
		if err = shareLock(ctx, tx, id); err != nil {
			return err
		}
		if doc.Detail, err = s.detailIn(ctx, tx, id); err != nil {
			return err
		}
		if doc.Status == StatusRevoked {
			return ConflictError{"revoked", "This certificate has been revoked, so it cannot be printed or downloaded."}
		}
		if err := tx.QueryRow(ctx, `SELECT name FROM tenants WHERE id = app_current_tenant()`).Scan(&doc.SchoolName); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "certificates.pdf", ResourceType: "certificate", ResourceID: id})
	})
	return doc, err
}

type studentFacts struct {
	first, name, code, gender string
	apaar, dob, admission     *string
}

func day(s *string) string {
	if s == nil {
		return ""
	}
	if t, err := time.Parse(crud.DateLayout, *s); err == nil {
		return t.Format("02 Jan 2006")
	}
	return *s
}

func title(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Issue renders a template for a student and saves the result as a new certificate. The student may be in any status
// (a former student may need a bonafide or character certificate); the template must be active. A placeholder the
// student has no value for (for example the class of a student with no enrolment) refuses the issue and names it, so a
// certificate is never printed with a blank where a fact should be. A refused issue gives its number back.
func (s Service) Issue(ctx context.Context, a audit.Actor, in Input) (Detail, error) {
	in, err := normalise(in, Today(time.Now()))
	if err != nil {
		return Detail{}, err
	}
	var out Detail
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var tCode, tTitle, tBody, tStatus string
		var tSal, tSigned *string
		err := tx.QueryRow(ctx, `SELECT code, title, body, status, salutation, signed_by FROM certificate_templates WHERE id::text = $1 AND deleted_at IS NULL`, in.TemplateID).
			Scan(&tCode, &tTitle, &tBody, &tStatus, &tSal, &tSigned)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "templateId", Code: "not_found", Message: "This certificate does not exist."}}
		}
		if err != nil {
			return err
		}
		if tStatus != "active" {
			return crud.FieldErrors{{Field: "templateId", Code: "inactive", Message: "This certificate is switched off, so it cannot be issued."}}
		}
		var st studentFacts
		err = tx.QueryRow(ctx, `SELECT btrim(first_name || ' ' || COALESCE(middle_name || ' ', '') || COALESCE(last_name, '')), first_name, registration_code, gender,
			apaar_id, date_of_birth::text, admission_date::text FROM students WHERE id::text = $1 AND deleted_at IS NULL`, in.StudentID).
			Scan(&st.name, &st.first, &st.code, &st.gender, &st.apaar, &st.dob, &st.admission)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "studentId", Code: "not_found", Message: "This student does not exist."}}
		}
		if err != nil {
			return err
		}
		vals := map[string]string{
			"student.name": st.name, "student.firstName": st.first, "student.registrationCode": st.code, "student.apaarId": derefStr(st.apaar),
			"student.dateOfBirth": day(st.dob), "student.gender": title(st.gender), "student.admissionDate": day(st.admission),
			"certificate.issuedOn": day(in.IssuedOn),
		}
		if err := enrolmentValues(ctx, tx, in.StudentID, vals); err != nil {
			return err
		}
		var school string
		if err := tx.QueryRow(ctx, `SELECT name FROM tenants WHERE id = app_current_tenant()`).Scan(&school); err != nil {
			return err
		}
		vals["school.name"] = school
		if vals["guardian.names"], err = guardianNames(ctx, tx, in.StudentID); err != nil {
			return err
		}
		var number string
		if err := tx.QueryRow(ctx, `SELECT next_certificate_number(app_current_tenant())`).Scan(&number); err != nil {
			return err
		}
		vals["certificate.number"] = number

		body, missing := placeholders.Render(tBody, vals)
		var sal *string
		if tSal != nil {
			r, m := placeholders.Render(*tSal, vals)
			sal, missing = &r, union(missing, m)
		}
		if len(missing) > 0 {
			labels := make([]string, len(missing))
			for i, n := range missing {
				labels[i] = placeholders.Label(placeholders.Certificate, n)
			}
			return crud.FieldErrors{{Field: "studentId", Code: "missing_student_data", Message: "This certificate needs details the student does not have yet: " + strings.Join(labels, ", ") + "."}}
		}
		var id string
		err = tx.QueryRow(ctx, `INSERT INTO certificates (tenant_id, certificate_no, template_id, template_code, template_title, student_id, student_name, student_code,
			issued_on, remarks, salutation, body, signed_by, created_by, updated_by)
			VALUES (app_current_tenant(), $1, $2::uuid, $3, $4, $5::uuid, $6, $7, $8::date, $9, $10, $11, $12, NULLIF($13, '')::uuid, NULLIF($13, '')::uuid) RETURNING id::text`,
			number, in.TemplateID, tCode, tTitle, in.StudentID, st.name, st.code, *in.IssuedOn, in.Remarks, sal, body, tSigned, a.UserID).Scan(&id)
		if err != nil {
			return err
		}
		if out, err = s.detailIn(ctx, tx, id); err != nil {
			return err
		}
		// the trail names the certificate and who it is for, never the text or the remarks
		return audit.Record(ctx, tx, a, audit.Entry{Action: "certificates.issue", ResourceType: "certificate", ResourceID: id,
			After: map[string]any{"number": number, "templateCode": tCode, "studentId": in.StudentID, "issuedOn": *in.IssuedOn}})
	})
	return out, err
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func union(a, b []string) []string {
	out := append([]string{}, a...)
	for _, n := range b {
		dup := false
		for _, o := range out {
			dup = dup || o == n
		}
		if !dup {
			out = append(out, n)
		}
	}
	return out
}

// enrolmentValues adds class, section, roll number and year from the student's current enrolment: the enrolled one,
// else the latest year. Values stay empty when the student has no enrolment.
func enrolmentValues(ctx context.Context, tx pgx.Tx, studentID string, vals map[string]string) error {
	var class, section, roll, year *string
	err := tx.QueryRow(ctx, `SELECT c.name, sc.name, e.roll_number, y.name
		FROM student_enrollments e
		JOIN classes c ON c.tenant_id = e.tenant_id AND c.id = e.class_id
		JOIN sections sc ON sc.tenant_id = e.tenant_id AND sc.id = e.section_id
		JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id
		WHERE e.student_id::text = $1 AND e.deleted_at IS NULL
		ORDER BY (e.status = 'enrolled') DESC, y.start_date DESC LIMIT 1`, studentID).Scan(&class, &section, &roll, &year)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	vals["student.className"], vals["student.sectionName"], vals["student.rollNumber"], vals["year.name"] = derefStr(class), derefStr(section), derefStr(roll), derefStr(year)
	return nil
}

func guardianNames(ctx context.Context, tx pgx.Tx, studentID string) (string, error) {
	rows, err := tx.Query(ctx, `SELECT g.name, sg.relation FROM student_guardians sg JOIN guardians g ON g.tenant_id = sg.tenant_id AND g.id = sg.guardian_id
		WHERE sg.student_id::text = $1 AND sg.deleted_at IS NULL AND g.deleted_at IS NULL ORDER BY sg.is_primary DESC, g.name`, studentID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n, rel string
		if err := rows.Scan(&n, &rel); err != nil {
			return "", err
		}
		names = append(names, fmt.Sprintf("%s (%s)", n, title(rel)))
	}
	return strings.Join(names, ", "), rows.Err()
}

// lock reads the status of a certificate and holds its row, so two simultaneous changes take turns.
func lock(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM certificates WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

// shareLock holds a certificate row FOR SHARE: a concurrent revoke (FOR UPDATE) waits for the reader to finish, and a
// read that starts after the revoke sees it.
func shareLock(ctx context.Context, tx pgx.Tx, id string) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM certificates WHERE id::text = $1 AND deleted_at IS NULL FOR SHARE`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Print records that copies of the certificate were printed: one history row, and the printed and copies counts of the
// certificate go up. A revoked certificate cannot be printed (409 "revoked").
func (s Service) Print(ctx context.Context, a audit.Actor, id string, copies int) (Certificate, error) {
	if copies < 1 || copies > MaxCopies {
		return Certificate{}, crud.FieldErrors{{Field: "copies", Code: "out_of_range", Message: fmt.Sprintf("Print between 1 and %d copies at a time.", MaxCopies)}}
	}
	var out Certificate
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		status, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if status == StatusRevoked {
			return ConflictError{"revoked", "This certificate has been revoked, so it cannot be printed."}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO certificate_prints (tenant_id, certificate_id, copies, printed_by) VALUES (app_current_tenant(), $1::uuid, $2, NULLIF($3, '')::uuid)`, id, copies, a.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE certificates SET print_count = print_count + 1, copies_printed = copies_printed + $2, last_printed_at = now(), updated_by = NULLIF($3, '')::uuid WHERE id::text = $1`,
			id, copies, a.UserID); err != nil {
			return err
		}
		if out, err = s.store().GetIn(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "certificates.print", ResourceType: "certificate", ResourceID: id,
			After: map[string]any{"copies": copies, "printCount": out.PrintCount, "copiesPrinted": out.CopiesPrinted}})
	})
	return out, err
}

// Revoke withdraws an issued certificate with a reason. It stays on file with its number; it cannot be printed or
// downloaded afterwards. Revoking twice is 409 "already_revoked". The reason is kept on the certificate, not in the trail.
func (s Service) Revoke(ctx context.Context, a audit.Actor, id, reason string) (Certificate, error) {
	reason = strings.TrimSpace(reason)
	var fe crud.FieldErrors
	if reason == "" {
		fe.Add("reason", "required", "Say why the certificate is being revoked.")
	} else {
		fe.Optional("reason", "reason", &reason, 500)
	}
	if err := fe.OrNil(); err != nil {
		return Certificate{}, err
	}
	var out Certificate
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		status, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if status == StatusRevoked {
			return ConflictError{"already_revoked", "This certificate has already been revoked."}
		}
		if _, err := tx.Exec(ctx, `UPDATE certificates SET status = 'revoked', revoked_at = now(), revoked_by = NULLIF($3, '')::uuid, revoke_reason = $2, updated_by = NULLIF($3, '')::uuid WHERE id::text = $1`,
			id, reason, a.UserID); err != nil {
			return err
		}
		if out, err = s.store().GetIn(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "certificates.revoke", ResourceType: "certificate", ResourceID: id,
			Before: map[string]any{"status": StatusIssued}, After: map[string]any{"status": StatusRevoked, "number": out.Number}})
	})
	return out, err
}
