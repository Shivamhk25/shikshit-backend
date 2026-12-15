package apiv1_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
	"github.com/jackc/pgx/v5"
)

type certOut struct {
	ID, Number, IssuedOn, Status, Body string
	RevokeReason                       *string
	PrintCount, CopiesPrinted          int
	Template                           struct{ Code, Title string }
	Student                            struct{ Name, Code string }
	Salutation, SignedBy               *string
}

type certPage struct {
	Items []certOut
	Page  struct{ Total int }
}

// certFixture adds two classes of student: Asha, enrolled with a guardian and an APAAR ID, and Bina, who has no
// enrolment. It returns their ids.
func (s accessStack) certFixture(t *testing.T) (asha, bina string) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.adm.Exec(bg, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var id string
		if err := s.adm.QueryRow(bg, q, args...).Scan(&id); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		return id
	}
	year := one(`INSERT INTO academic_years (tenant_id, code, name, start_date, end_date, is_current) VALUES ($1, 'Y27', '2026-27', '2026-04-01', '2027-03-31', true) RETURNING id::text`, s.tenantID)
	class := one(`INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'C6', 'Class 6') RETURNING id::text`, s.tenantID)
	section := one(`INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'A', 'A') RETURNING id::text`, s.tenantID)
	asha = one(`INSERT INTO students (tenant_id, registration_code, first_name, last_name, gender, date_of_birth, admission_date, apaar_id, mobile, parent_email)
		VALUES ($1, 'REG-1', 'Asha', 'Rao', 'female', '2014-03-14', '2020-04-01', '123456789012', '9876500001', 'asha.parent@example.test') RETURNING id::text`, s.tenantID)
	bina = one(`INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth) VALUES ($1, 'REG-2', 'Bina', 'female', '2015-01-02') RETURNING id::text`, s.tenantID)
	exec(`INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id, roll_number) VALUES ($1, $2, $3, $4, $5, '17')`, s.tenantID, asha, year, class, section)
	g := one(`INSERT INTO guardians (tenant_id, name, phone, email) VALUES ($1, 'Ramesh Rao', '9876543210', 'ramesh.rao@example.test') RETURNING id::text`, s.tenantID)
	exec(`INSERT INTO student_guardians (tenant_id, student_id, guardian_id, relation, is_primary) VALUES ($1, $2, $3, 'father', true)`, s.tenantID, asha, g)
	return asha, bina
}

const certBody = `{"code":"BON","title":"Bonafide Certificate","signedBy":"Principal","salutation":"To whom it may concern, {{certificate.number}}",` +
	`"body":"This is to certify that {{student.name}} (APAAR {{student.apaarId}}), born {{student.dateOfBirth}}, child of {{guardian.names}}, studies in {{student.className}} {{student.sectionName}}, roll {{student.rollNumber}}, year {{year.name}}, at {{school.name}}.\n\nIssued on {{certificate.issuedOn}}."}`

// TestCertificatesIssueRenderAndKeepASnapshot: issuing renders the template with the student's data, numbers it
// per institute, and what was issued does not change when the student or the template is edited afterwards. Phones and
// emails never reach the text; the APAAR ID does. A student with no enrolment cannot be given a certificate that needs a
// class, and the failed attempt does not use up a number.
func TestCertificatesIssueRenderAndKeepASnapshot(t *testing.T) {
	s := newAccessStack(t)
	clerk := s.signIn(t, "clerk").AccessToken
	asha, bina := s.certFixture(t)
	tpl := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, certBody)).ID

	rec := s.call("POST", "/certificates", clerk, `{"studentId":"`+asha+`","templateId":"`+tpl+`","issuedOn":"2026-12-02","remarks":"for the bank"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("issue = %d %s", rec.Code, rec.Body)
	}
	c := decode[certOut](t, rec)
	if c.Number != "CRT-000001" || c.Status != "issued" || c.IssuedOn != "2026-12-02" || c.PrintCount != 0 {
		t.Errorf("issued = %+v", c)
	}
	for _, want := range []string{"Asha Rao", "APAAR 123456789012", "14 Mar 2014", "Ramesh Rao (Father)", "Class 6 A", "roll 17", "2026-27", "Issued on 02 Dec 2026."} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("body misses %q: %s", want, c.Body)
		}
	}
	if c.Salutation == nil || !strings.Contains(*c.Salutation, "CRT-000001") || c.SignedBy == nil || *c.SignedBy != "Principal" || strings.Contains(c.Body, "{{") {
		t.Errorf("salutation/signature/placeholders = %v %v %q", c.Salutation, c.SignedBy, c.Body)
	}
	for _, secret := range []string{"9876543210", "9876500001", "example.test"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the certificate shows contact detail %q", secret)
		}
	}

	// a student without an enrolment lacks the class: refused, naming it, and no number is spent
	r := s.call("POST", "/certificates", clerk, `{"studentId":"`+bina+`","templateId":"`+tpl+`"}`)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "missing_student_data") || !strings.Contains(r.Body.String(), "Class") {
		t.Errorf("student without class = %d %s", r.Code, r.Body)
	}
	plain := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, `{"code":"NAME","title":"Name proof","body":"{{student.name}} is a student of {{school.name}}."}`)).ID
	c2 := decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+bina+`","templateId":"`+plain+`"}`))
	if c2.Number != "CRT-000002" {
		t.Errorf("second number = %q, want CRT-000002 (a refused issue must not use a number)", c2.Number)
	}

	// edits after issue change nothing that was issued
	if _, err := s.adm.Exec(bg, `UPDATE students SET first_name = 'Changed' WHERE id = $1`, asha); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE certificate_templates SET body = 'rewritten {{student.name}}', title = 'Renamed' WHERE id = $1`, tpl); err != nil {
		t.Fatal(err)
	}
	again := decode[certOut](t, s.call("GET", "/certificates/"+c.ID, clerk, ""))
	if again.Body != c.Body || again.Student.Name != "Asha Rao" || again.Template.Title != "Bonafide Certificate" {
		t.Errorf("snapshot changed: %+v", again)
	}

	// validation
	for name, tc := range map[string]struct{ body, field, code string }{
		"future date":   {`{"studentId":"` + asha + `","templateId":"` + plain + `","issuedOn":"2999-01-01"}`, "issuedOn", "in_future"},
		"long remarks":  {`{"studentId":"` + asha + `","templateId":"` + plain + `","remarks":"` + strings.Repeat("a", 501) + `"}`, "remarks", "too_long"},
		"no such stud.": {`{"studentId":"00000000-0000-0000-0000-000000000001","templateId":"` + plain + `"}`, "studentId", "not_found"},
		"no such templ": {`{"studentId":"` + asha + `","templateId":"00000000-0000-0000-0000-000000000001"}`, "templateId", "not_found"},
	} {
		if r := s.call("POST", "/certificates", clerk, tc.body); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.field) || !strings.Contains(r.Body.String(), tc.code) {
			t.Errorf("%s = %d %s, want 400 %s %s", name, r.Code, r.Body, tc.field, tc.code)
		}
	}
	if _, err := s.adm.Exec(bg, `UPDATE certificate_templates SET status = 'inactive' WHERE id = $1`, plain); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/certificates", clerk, `{"studentId":"`+asha+`","templateId":"`+plain+`"}`); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "inactive") {
		t.Errorf("inactive template = %d %s", r.Code, r.Body)
	}

	// the database itself refuses to change what was issued, and the application role cannot delete
	if _, err := s.adm.Exec(bg, `UPDATE certificates SET body = 'x' WHERE id = $1`, c.ID); err == nil {
		t.Error("the database let an issued certificate's text change")
	}
	if _, err := s.adm.Exec(bg, `UPDATE certificates SET deleted_at = now() WHERE id = $1`, c.ID); err == nil {
		t.Error("the database let an issued certificate be soft-deleted")
	}
	if _, err := s.pool.Exec(bg, `DELETE FROM certificates`); err == nil {
		t.Error("the application role could delete certificates")
	}

	// numbers are per institute: a second institute starts at 1
	var other string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('other-school', 'Other School') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	var n string
	if err := s.adm.QueryRow(bg, `SELECT next_certificate_number($1::uuid)`, other).Scan(&n); err != nil || n != "CRT-000001" {
		t.Errorf("other institute's first number = %q %v", n, err)
	}
	for _, tbl := range []string{"certificates", "certificate_prints", "certificate_counters"} {
		var rls bool
		var pol int
		_ = s.adm.QueryRow(bg, `SELECT c.relrowsecurity, (SELECT count(*) FROM pg_policies p WHERE p.tablename = c.relname) FROM pg_class c WHERE c.relname = $1`, tbl).Scan(&rls, &pol)
		if !rls || pol == 0 {
			t.Errorf("%s has no row-level security (%v, %d policies)", tbl, rls, pol)
		}
	}
}

// TestCertificatesFollowThePermissionMatrix: the Registrar manages certificates; the Principal only views (and
// downloads); a Teacher, whose crt view grant is for class sections, the Accountant and a user with no role are refused
// everything. Every read and change is audited, and the audit never copies the student's name or the text.
func TestCertificatesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	clerk, pria, tina, acct, nobody := s.signIn(t, "clerk").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	boss := s.signIn(t, "boss").AccessToken
	asha, _ := s.certFixture(t)
	tpl := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, certBody)).ID

	// the Admin issues too
	if r := s.call("POST", "/certificates", boss, `{"studentId":"`+asha+`","templateId":"`+tpl+`"}`); r.Code != http.StatusCreated {
		t.Fatalf("admin issue = %d %s", r.Code, r.Body)
	}
	c := decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+asha+`","templateId":"`+tpl+`"}`))
	one := "/certificates/" + c.ID
	issue := `{"studentId":"` + asha + `","templateId":"` + tpl + `"}`

	reads := [][3]string{{"GET", "/certificates", ""}, {"GET", one, ""}, {"GET", one + "/certificate.pdf", ""}}
	writes := [][3]string{{"POST", "/certificates", issue}, {"POST", one + "/prints", `{"copies":1}`}, {"POST", one + "/revoke", `{"reason":"x"}`}}
	for name, tok := range map[string]string{"teacher": tina, "accountant": acct, "nobody": nobody} {
		for _, o := range append(append([][3]string{}, reads...), writes...) {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, o := range reads {
		if r := s.call(o[0], o[1], pria, o[2]); r.Code != http.StatusOK {
			t.Errorf("principal %s %s = %d %s", o[0], o[1], r.Code, r.Body)
		}
	}
	for _, o := range writes {
		if r := s.call(o[0], o[1], pria, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("principal %s %s = %d, want 403", o[0], o[1], r.Code)
		}
	}
	// the Principal still manages certificate templates
	if r := s.call("POST", "/certificate-templates", pria, `{"code":"P1","title":"P","body":"{{student.name}}"}`); r.Code != http.StatusCreated {
		t.Errorf("principal template create = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/certificates/00000000-0000-0000-0000-000000000009", clerk, ""); r.Code != http.StatusNotFound {
		t.Errorf("unknown id = %d", r.Code)
	}

	// the registrar's whole life of a certificate
	pdf := s.call("GET", one+"/certificate.pdf", clerk, "")
	if pdf.Code != http.StatusOK || !strings.HasPrefix(pdf.Body.String(), "%PDF") || pdf.Header().Get("Content-Disposition") != `attachment; filename="certificate-`+c.Number+`.pdf"` {
		t.Errorf("pdf = %d %q %q", pdf.Code, pdf.Header().Get("Content-Disposition"), pdf.Body.String()[:min(8, pdf.Body.Len())])
	}
	for _, bad := range []string{`{"copies":0}`, `{"copies":51}`} {
		if r := s.call("POST", one+"/prints", clerk, bad); r.Code != http.StatusBadRequest {
			t.Errorf("print %s = %d", bad, r.Code)
		}
	}
	p1 := decode[certOut](t, s.call("POST", one+"/prints", clerk, `{"copies":3}`))
	p2 := decode[certOut](t, s.call("POST", one+"/prints", clerk, `{"copies":2}`))
	if p1.PrintCount != 1 || p1.CopiesPrinted != 3 || p2.PrintCount != 2 || p2.CopiesPrinted != 5 {
		t.Errorf("prints = %+v %+v", p1, p2)
	}
	// downloading the PDF is not a print
	if g := decode[certOut](t, s.call("GET", one, clerk, "")); g.PrintCount != 2 {
		t.Errorf("print count after downloads = %d", g.PrintCount)
	}
	var rows int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM certificate_prints WHERE certificate_id = $1 AND printed_by IS NOT NULL`, c.ID).Scan(&rows)
	if rows != 2 {
		t.Errorf("print history rows = %d", rows)
	}

	if r := s.call("POST", one+"/revoke", clerk, `{"reason":"  "}`); r.Code != http.StatusBadRequest {
		t.Errorf("revoke without reason = %d", r.Code)
	}
	rv := s.call("POST", one+"/revoke", clerk, `{"reason":"issued to the wrong student"}`)
	if rv.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", rv.Code, rv.Body)
	}
	if got := decode[certOut](t, rv); got.Status != "revoked" || got.RevokeReason == nil || *got.RevokeReason != "issued to the wrong student" {
		t.Errorf("revoked = %+v", got)
	}
	for _, o := range [][3]string{{"POST", one + "/revoke", `{"reason":"again"}`}, {"POST", one + "/prints", `{"copies":1}`}, {"GET", one + "/certificate.pdf", ""}} {
		if r := s.call(o[0], o[1], clerk, o[2]); r.Code != http.StatusConflict {
			t.Errorf("revoked %s %s = %d, want 409", o[0], o[1], r.Code)
		}
	}
	if r := s.call("DELETE", one, clerk, ""); r.Code == http.StatusNoContent || r.Code == http.StatusOK {
		t.Errorf("a certificate can be deleted: %d", r.Code)
	}
	// a revoked certificate stays on file and still reads
	if g := decode[certOut](t, s.call("GET", one, clerk, "")); g.Status != "revoked" || g.PrintCount != 2 {
		t.Errorf("revoked certificate = %+v", g)
	}

	// the audit has every step, and nothing personal
	for _, a := range []string{"certificates.issue", "certificates.print", "certificates.revoke", "certificates.view", "certificates.list", "certificates.pdf"} {
		var n int
		_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = $1`, a).Scan(&n)
		if n == 0 {
			t.Errorf("no audit row for %s", a)
		}
	}
	var leaked int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'certificate' AND (coalesce(before::text, '') || coalesce(after::text, '')) ~* '(asha|ramesh|certify|wrong student|123456789012)'`).Scan(&leaked)
	if leaked != 0 {
		t.Errorf("%d audit rows copy personal data or the text", leaked)
	}
}

// TestCertificatesListFiltersAndPdfLatinOnly: the list filters by status, certificate and student, searches by number
// and student, sorts, and pages; a certificate whose saved text has letters the PDF fonts cannot draw is refused as a PDF
// with 422 pdf_unsupported_text (A-28) while the JSON still reads, and the answer never repeats the text.
func TestCertificatesListFiltersAndPdfLatinOnly(t *testing.T) {
	s := newAccessStack(t)
	clerk := s.signIn(t, "clerk").AccessToken
	asha, bina := s.certFixture(t)
	plain := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, `{"code":"NAME","title":"Name proof","body":"{{student.name}} studies at {{school.name}}."}`)).ID
	other := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, `{"code":"CONDUCT","title":"Conduct","body":"{{student.name}} has good conduct."}`)).ID
	var ids []string
	for _, c := range [][2]string{{asha, plain}, {bina, plain}, {asha, other}} {
		ids = append(ids, decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+c[0]+`","templateId":"`+c[1]+`"}`)).ID)
	}
	s.call("POST", "/certificates/"+ids[1]+"/revoke", clerk, `{"reason":"duplicate"}`)

	total := func(q string) (int, certPage) {
		p := decode[certPage](t, s.call("GET", "/certificates"+q, clerk, ""))
		return p.Page.Total, p
	}
	for q, want := range map[string]int{"": 3, "?status=revoked": 1, "?status=issued": 2, "?templateId=" + other: 1, "?studentId=" + asha: 2,
		"?q=CRT-000002": 1, "?q=bina": 1, "?q=REG-1": 2, "?q=conduct": 1, "?q=nobody": 0} {
		if n, _ := total(q); n != want {
			t.Errorf("list %q total = %d, want %d", q, n, want)
		}
	}
	if _, p := total("?sort=number"); p.Items[0].Number != "CRT-000001" {
		t.Errorf("sort=number first = %s", p.Items[0].Number)
	}
	if _, p := total(""); p.Items[0].Number != "CRT-000003" || p.Items[0].Student.Code != "REG-1" {
		t.Errorf("default sort (newest first) = %+v", p.Items[0])
	}
	if _, p := total("?pageSize=2&page=2"); len(p.Items) != 1 {
		t.Errorf("page 2 of size 2 has %d rows", len(p.Items))
	}
	if r := s.call("GET", "/certificates?status=lost", clerk, ""); r.Code != http.StatusBadRequest {
		t.Errorf("bad status = %d", r.Code)
	}
	if r := s.call("GET", "/certificates?sort=body", clerk, ""); r.Code != http.StatusBadRequest {
		t.Errorf("bad sort = %d", r.Code)
	}

	var devanagari string
	if err := s.adm.QueryRow(bg, `INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth) VALUES ($1, 'REG-3', 'आशा', 'female', '2015-01-02') RETURNING id::text`, s.tenantID).Scan(&devanagari); err != nil {
		t.Fatal(err)
	}
	c := decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+devanagari+`","templateId":"`+plain+`"}`))
	r := s.call("GET", "/certificates/"+c.ID+"/certificate.pdf", clerk, "")
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body.String(), "pdf_unsupported_text") || !strings.Contains(r.Body.String(), "Certificate text") || strings.Contains(r.Body.String(), "आशा") {
		t.Errorf("devanagari pdf = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/certificates/"+c.ID, clerk, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "आशा") {
		t.Errorf("devanagari json = %d", r.Code)
	}
}

// TestCertificatesOfAnotherInstituteAreInvisible: a certificate of another institute cannot be read, downloaded,
// printed or revoked through this institute's API (404), and this institute's certificate is invisible from the other
// institute's database session (row-level security), for reads and for writes.
func TestCertificatesOfAnotherInstituteAreInvisible(t *testing.T) {
	s := newAccessStack(t)
	clerk := s.signIn(t, "clerk").AccessToken
	asha, _ := s.certFixture(t)
	tpl := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, certBody)).ID
	mine := decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+asha+`","templateId":"`+tpl+`"}`))

	one := func(q string, args ...any) string {
		t.Helper()
		var id string
		if err := s.adm.QueryRow(bg, q, args...).Scan(&id); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		return id
	}
	rival := one(`INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`)
	rs := one(`INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth) VALUES ($1, 'R-1', 'Rita', 'female', '2014-01-01') RETURNING id::text`, rival)
	rt := one(`INSERT INTO certificate_templates (tenant_id, code, title, body) VALUES ($1, 'BON', 'Bonafide', 'x') RETURNING id::text`, rival)
	theirs := one(`INSERT INTO certificates (tenant_id, certificate_no, template_id, template_code, template_title, student_id, student_name, student_code, issued_on, body)
		VALUES ($1, 'CRT-000001', $2, 'BON', 'Bonafide', $3, 'Rita', 'R-1', '2026-12-01', 'Rita studies here.') RETURNING id::text`, rival, rt, rs)

	for _, o := range [][3]string{{"GET", "/certificates/" + theirs, ""}, {"GET", "/certificates/" + theirs + "/certificate.pdf", ""},
		{"POST", "/certificates/" + theirs + "/revoke", `{"reason":"x"}`}, {"POST", "/certificates/" + theirs + "/prints", `{"copies":1}`}} {
		if r := s.call(o[0], o[1], clerk, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", o[0], o[1], r.Code)
		}
	}
	if p := decode[certPage](t, s.call("GET", "/certificates", clerk, "")); p.Page.Total != 1 || p.Items[0].Number != mine.Number {
		t.Errorf("list shows %+v", p)
	}
	var status string
	_ = s.adm.QueryRow(bg, `SELECT status FROM certificates WHERE id = $1`, theirs).Scan(&status)
	if status != "issued" {
		t.Errorf("the other institute's certificate is now %q", status)
	}

	// from the other institute's session, this institute's certificate does not exist
	err := tenancy.WithTx(bg, s.pool, rival, tenancy.TierTenant, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM certificates WHERE id = $1`, mine.ID).Scan(&n); err != nil || n != 0 {
			t.Errorf("the other institute reads this certificate: %d %v", n, err)
		}
		tag, err := tx.Exec(ctx, `UPDATE certificates SET status = 'revoked', revoked_at = now(), revoke_reason = 'x' WHERE id = $1`, mine.ID)
		if err != nil || tag.RowsAffected() != 0 {
			t.Errorf("the other institute revoked this certificate: %d %v", tag.RowsAffected(), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestCertificateNumbersAreUniqueAndGapFreeUnderConcurrentIssue: ten simultaneous issues take turns on the counter.
func TestCertificateNumbersAreUniqueAndGapFreeUnderConcurrentIssue(t *testing.T) {
	s := newAccessStack(t)
	clerk := s.signIn(t, "clerk").AccessToken
	asha, _ := s.certFixture(t)
	tpl := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, certBody)).ID
	body := `{"studentId":"` + asha + `","templateId":"` + tpl + `"}`

	const n = 10
	var wg sync.WaitGroup
	numbers := make([]string, n)
	codes := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := s.call("POST", "/certificates", clerk, body)
			codes[i] = rec.Code
			if rec.Code == http.StatusCreated {
				var c certOut
				_ = json.Unmarshal(rec.Body.Bytes(), &c)
				numbers[i] = c.Number
			}
		}(i)
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusCreated {
			t.Fatalf("issue %d = %d", i, c)
		}
	}
	sort.Strings(numbers)
	for i, got := range numbers {
		if want := fmt.Sprintf("CRT-%06d", i+1); got != want {
			t.Fatalf("numbers = %v, want CRT-000001..CRT-%06d with no repeat or gap", numbers, n)
		}
	}
}

// TestCertificateTriggerAndGrantsKeepTheRecordHonest: who issued and revoked never changes, the tenant never moves, the
// print counts never go down, and the application role cannot edit or delete print history or delete a counter.
func TestCertificateTriggerAndGrantsKeepTheRecordHonest(t *testing.T) {
	s := newAccessStack(t)
	clerk := s.signIn(t, "clerk").AccessToken
	asha, _ := s.certFixture(t)
	tpl := decode[struct{ ID string }](t, s.call("POST", "/certificate-templates", clerk, certBody)).ID
	c := decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+asha+`","templateId":"`+tpl+`"}`))
	s.call("POST", "/certificates/"+c.ID+"/prints", clerk, `{"copies":3}`)
	s.call("POST", "/certificates/"+c.ID+"/revoke", clerk, `{"reason":"wrong student"}`)

	var other string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE username = 'boss'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	var rival string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&rival); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"change revoked_by": `UPDATE certificates SET revoked_by = '` + other + `' WHERE id = $1`,
		"clear revoked_by":  `UPDATE certificates SET revoked_by = NULL WHERE id = $1`,
		"change created_by": `UPDATE certificates SET created_by = '` + other + `' WHERE id = $1`,
		"clear created_by":  `UPDATE certificates SET created_by = NULL WHERE id = $1`,
		"move tenant":       `UPDATE certificates SET tenant_id = '` + rival + `' WHERE id = $1`,
	} {
		if _, err := s.adm.Exec(bg, q, c.ID); err == nil {
			t.Errorf("the database allowed: %s", name)
		}
	}

	if _, err := s.pool.Exec(bg, `UPDATE certificate_prints SET copies = 50`); err == nil {
		t.Error("the application role could edit print history")
	}
	if _, err := s.pool.Exec(bg, `DELETE FROM certificate_prints`); err == nil {
		t.Error("the application role could delete print history")
	}
	if _, err := s.pool.Exec(bg, `DELETE FROM certificate_counters`); err == nil {
		t.Error("the application role could delete a counter")
	}
	// printing and numbering still work on the reduced grants
	c2 := decode[certOut](t, s.call("POST", "/certificates", clerk, `{"studentId":"`+asha+`","templateId":"`+tpl+`"}`))
	if c2.Number != "CRT-000002" {
		t.Errorf("second number = %q", c2.Number)
	}
	if r := s.call("POST", "/certificates/"+c2.ID+"/prints", clerk, `{"copies":2}`); r.Code != http.StatusOK && r.Code != http.StatusCreated {
		t.Errorf("print on the reduced grants = %d %s", r.Code, r.Body)
	}
	// on a certificate that is still issued, the counts can go up but never down
	if _, err := s.adm.Exec(bg, `UPDATE certificates SET print_count = print_count + 1, copies_printed = copies_printed + 1 WHERE id = $1`, c2.ID); err != nil {
		t.Errorf("the database refused to raise the print counts: %v", err)
	}
	for name, q := range map[string]string{
		"lower print_count":    `UPDATE certificates SET print_count = print_count - 1 WHERE id = $1`,
		"lower copies_printed": `UPDATE certificates SET copies_printed = copies_printed - 1 WHERE id = $1`,
	} {
		if _, err := s.adm.Exec(bg, q, c2.ID); err == nil {
			t.Errorf("the database allowed: %s", name)
		}
	}
}
