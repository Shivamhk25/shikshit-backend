package apiv1_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestCertificateTemplatesFollowThePermissionMatrix: the Registrar and the Principal manage certificate templates; a
// Teacher (whose crt view grant is for class sections) reads them, because they are school data, but is refused every
// write; the Accountant and a user with no role are refused. The body may only use the listed placeholders, and never
// HTML. Every change is audited.
func TestCertificateTemplatesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	clerk, pria, tina, acct, nobody := s.signIn(t, "clerk").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken

	body := `{"code":"BON","title":"Bonafide Certificate","signedBy":"Principal","printQr":true,"salutation":"To whom it may concern",` +
		`"body":"This is to certify that {{student.name}} ({{ student.registrationCode }}) is a student of {{student.className}} at {{school.name}}."}`
	rec := s.call("POST", "/certificate-templates", clerk, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("registrar create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Status, Body string
		PrintQr          bool
	}](t, rec)
	if got.Status != "active" || !got.PrintQr || !strings.Contains(got.Body, "{{ student.registrationCode }}") {
		t.Errorf("created = %+v", got)
	}
	one := "/certificate-templates/" + got.ID

	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		for _, o := range [][3]string{{"GET", "/certificate-templates", ""}, {"GET", one, ""}, {"GET", "/certificate-templates/placeholders", ""}, {"POST", "/certificate-templates", body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, p := range []string{"/certificate-templates", one, "/certificate-templates/placeholders"} {
		if r := s.call("GET", p, tina, ""); r.Code != http.StatusOK {
			t.Errorf("teacher GET %s = %d %s", p, r.Code, r.Body)
		}
	}
	for _, o := range [][3]string{{"POST", "/certificate-templates", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], tina, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("teacher %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("PUT", one, pria, strings.Replace(body, "Bonafide Certificate", "Bonafide", 1)); r.Code != http.StatusOK {
		t.Errorf("principal edit = %d %s", r.Code, r.Body)
	}

	ph := decode[struct {
		Items []struct{ Name, Label, Example string }
	}](t, s.call("GET", "/certificate-templates/placeholders", clerk, ""))
	if len(ph.Items) < 10 || ph.Items[0].Name != "student.name" || ph.Items[0].Example == "" {
		t.Errorf("placeholders = %+v", ph.Items)
	}
	// A-37 (e): the APAAR ID is listed and accepted; phones and emails are not
	apaar := false
	for _, p := range ph.Items {
		apaar = apaar || (p.Name == "student.apaarId" && p.Label == "APAAR ID")
	}
	if !apaar {
		t.Errorf("placeholders miss student.apaarId: %+v", ph.Items)
	}
	if r := s.call("POST", "/certificate-templates", clerk, `{"code":"APR","title":"T","body":"{{student.name}}, APAAR ID {{student.apaarId}}"}`); r.Code != http.StatusCreated {
		t.Errorf("APAAR ID body = %d %s", r.Code, r.Body)
	}

	for name, c := range map[string]struct{ body, field, code string }{
		"unknown placeholder": {`{"code":"X1","title":"T","body":"Dear {{student.religion}}"}`, "body", "unknown_placeholder"},
		"html in the body":    {`{"code":"X2","title":"T","body":"<p>{{student.name}}</p>"}`, "body", "markup_not_allowed"},
		"unclosed":            {`{"code":"X3","title":"T","body":"Dear {{student.name"}`, "body", "unclosed_placeholder"},
		"salutation":          {`{"code":"X4","title":"T","salutation":"Dear {{parent.phone}}","body":"x"}`, "salutation", "unknown_placeholder"},
		"empty body":          {`{"code":"X5","title":"T","body":"  "}`, "body", "required"},
		"empty title":         {`{"code":"X6","title":" ","body":"x"}`, "title", "required"},
		"duplicate code":      {`{"code":"bon","title":"T","body":"x"}`, "code", "duplicate"},
		"long body":           {`{"code":"X7","title":"T","body":"` + strings.Repeat("a", 10001) + `"}`, "body", "too_long"},
		"bad status":          {`{"code":"X8","title":"T","body":"x","status":"draft"}`, "status", "invalid_choice"},
	} {
		r := s.call("POST", "/certificate-templates", clerk, c.body)
		v := decode[validationBody](t, r)
		if r.Code != http.StatusBadRequest || len(v.Errors) == 0 || v.Errors[0].Field != c.field || v.Errors[0].Code != c.code {
			t.Errorf("%s = %d %s, want 400 %s %s", name, r.Code, r.Body, c.field, c.code)
		}
	}
	// the refusal names the unknown placeholder
	if r := s.call("POST", "/certificate-templates", clerk, `{"code":"X9","title":"T","body":"{{student.name}} {{student.caste}}"}`); !strings.Contains(r.Body.String(), "{{student.caste}}") {
		t.Errorf("message does not name the placeholder: %s", r.Body)
	}
	// the database refuses HTML even when the service is bypassed
	if _, err := s.adm.Exec(bg, `INSERT INTO certificate_templates (tenant_id, code, title, body) VALUES ($1, 'RAW', 'Raw', '<b>x</b>')`, s.tenantID); err == nil {
		t.Error("the database stored an HTML body")
	}

	if r := s.call("DELETE", one, clerk, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("GET", one, clerk, ""); r.Code != http.StatusNotFound {
		t.Errorf("get deleted = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'certificate_template'`).Scan(&n)
	if n < 3 {
		t.Errorf("audit rows = %d, want at least 3", n)
	}
}

// TestPrintTemplatesKeepOneDefaultPerDocumentKind: the Registrar and the Accountant manage print templates and the
// Teacher reads them.
// At most one active template per document kind is the default (the database enforces it), notes may only use the
// tokens of their kind, and the field rules hold.
func TestPrintTemplatesKeepOneDefaultPerDocumentKind(t *testing.T) {
	s := newAccessStack(t)
	clerk, tina, acct := s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken

	receipt := `{"code":"R1","documentKind":"fee_receipt","title":"Fee Receipt","note":"Paid by {{receipt.method}}, ref {{receipt.reference}}","noteOnlyWhenApplies":true,"signedBy":"Cashier","perPage":2,"footerNote":"{{school.name}}","isDefault":true,"printQr":true}`
	rec := s.call("POST", "/print-templates", clerk, receipt)
	if rec.Code != http.StatusCreated {
		t.Fatalf("registrar create = %d %s", rec.Code, rec.Body)
	}
	first := decode[struct {
		ID        string
		PerPage   int
		IsDefault bool
	}](t, rec)
	if first.PerPage != 2 || !first.IsDefault {
		t.Errorf("created = %+v", first)
	}
	one := "/print-templates/" + first.ID

	// a second default for the same kind is refused; for another kind it is fine
	second := strings.NewReplacer(`"R1"`, `"R2"`, `"perPage":2`, `"perPage":1`).Replace(receipt)
	r := s.call("POST", "/print-templates", clerk, second)
	if v := decode[validationBody](t, r); r.Code != http.StatusBadRequest || len(v.Errors) != 1 || v.Errors[0].Field != "isDefault" || v.Errors[0].Code != "another_default" {
		t.Errorf("second default = %d %s", r.Code, r.Body)
	}
	tc := `{"code":"TC1","documentKind":"transfer_certificate","title":"Transfer Certificate","note":"Leaving for {{transfer.destinationSchool}}","isDefault":true}`
	if r := s.call("POST", "/print-templates", clerk, tc); r.Code != http.StatusCreated {
		t.Errorf("default of another kind = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/print-templates", clerk, strings.Replace(second, `"isDefault":true`, `"isDefault":false`, 1)); r.Code != http.StatusCreated {
		t.Errorf("non-default of the same kind = %d %s", r.Code, r.Body)
	}
	// the database keeps the rule even when the service is bypassed
	if _, err := s.adm.Exec(bg, `INSERT INTO print_templates (tenant_id, code, document_kind, title, is_default) VALUES ($1, 'RAW', 'fee_receipt', 'Raw', true)`, s.tenantID); err == nil || !strings.Contains(err.Error(), "print_templates_one_default_uq") {
		t.Errorf("direct second default: %v", err)
	}
	// once the first default is deleted, another may take its place
	if r := s.call("DELETE", one, clerk, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", r.Code)
	}
	if r := s.call("POST", "/print-templates", clerk, strings.Replace(second, `"R2"`, `"R3"`, 1)); r.Code != http.StatusCreated {
		t.Errorf("new default after delete = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/print-templates?documentKind=fee_receipt&isDefault=true", tina, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("teacher filter = %d %s", r.Code, r.Body)
	}

	for name, c := range map[string]struct{ body, field, code string }{
		"token of another kind":  {`{"code":"Y1","documentKind":"fee_receipt","title":"T","note":"{{transfer.reason}}"}`, "note", "unknown_placeholder"},
		"footer token":           {`{"code":"Y2","documentKind":"transfer_certificate","title":"T","footerNote":"{{receipt.total}}"}`, "footerNote", "unknown_placeholder"},
		"html in the note":       {`{"code":"Y3","documentKind":"fee_receipt","title":"T","note":"<i>x</i>"}`, "note", "markup_not_allowed"},
		"unknown kind":           {`{"code":"Y4","documentKind":"fee_due_slip","title":"T"}`, "documentKind", "invalid_choice"},
		"per page 0":             {`{"code":"Y5","documentKind":"fee_receipt","title":"T","perPage":0}`, "perPage", "out_of_range"},
		"per page 5":             {`{"code":"Y6","documentKind":"fee_receipt","title":"T","perPage":5}`, "perPage", "out_of_range"},
		"only-when without note": {`{"code":"Y7","documentKind":"fee_receipt","title":"T","noteOnlyWhenApplies":true}`, "noteOnlyWhenApplies", "no_note"},
		"inactive default":       {`{"code":"Y8","documentKind":"transfer_certificate","title":"T","isDefault":true,"status":"inactive"}`, "isDefault", "inactive_default"},
		"empty title":            {`{"code":"Y9","documentKind":"fee_receipt","title":""}`, "title", "required"},
	} {
		r := s.call("POST", "/print-templates", clerk, c.body)
		v := decode[validationBody](t, r)
		if r.Code != http.StatusBadRequest || len(v.Errors) != 1 || v.Errors[0].Field != c.field || v.Errors[0].Code != c.code {
			t.Errorf("%s = %d %s, want 400 %s %s", name, r.Code, r.Body, c.field, c.code)
		}
	}

	// tokens per kind; an unknown kind is 404
	tok := decode[struct {
		DocumentKind string
		Items        []struct{ Name string }
	}](t, s.call("GET", "/print-templates/tokens/fee_receipt", tina, ""))
	if tok.DocumentKind != "fee_receipt" || len(tok.Items) == 0 || tok.Items[0].Name != "school.name" {
		t.Errorf("tokens = %+v", tok)
	}
	if r := s.call("GET", "/print-templates/tokens/fee_due_slip", clerk, ""); r.Code != http.StatusNotFound {
		t.Errorf("unknown kind = %d", r.Code)
	}
	// A-37 (a): the Accountant manages print templates of every kind (and still no certificate template, see above)
	acctTC := strings.NewReplacer(`"TC1"`, `"TC9"`, `"isDefault":true`, `"isDefault":false`).Replace(tc)
	made := s.call("POST", "/print-templates", acct, acctTC)
	if made.Code != http.StatusCreated {
		t.Fatalf("accountant create transfer certificate template = %d %s", made.Code, made.Body)
	}
	mine := "/print-templates/" + decode[idBody](t, made).ID
	for _, o := range [][4]string{
		{"GET", "/print-templates", "", "200"}, {"GET", "/print-templates/tokens/fee_receipt", "", "200"}, {"GET", mine, "", "200"},
		{"PUT", mine, strings.Replace(acctTC, "Transfer Certificate", "TC", 1), "200"}, {"DELETE", mine, "", "204"},
	} {
		if r := s.call(o[0], o[1], acct, o[2]); r.Code != map[string]int{"200": http.StatusOK, "204": http.StatusNoContent}[o[3]] {
			t.Errorf("accountant %s %s = %d %s, want %s", o[0], o[1], r.Code, r.Body, o[3])
		}
	}
	if r := s.call("POST", "/print-templates", tina, tc); r.Code != http.StatusForbidden {
		t.Errorf("teacher create = %d, want 403", r.Code)
	}
}

// TestAnotherInstitutesTemplatesAreInvisible: templates of another institute never list, cannot be read, changed or
// deleted, and do not count against this institute's one-default rule or codes.
func TestAnotherInstitutesTemplatesAreInvisible(t *testing.T) {
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	var other, otherCert, otherPrint string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO certificate_templates (tenant_id, code, title, body) VALUES ($1, 'BON', 'Rival bonafide', 'x') RETURNING id::text`, other).Scan(&otherCert); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO print_templates (tenant_id, code, document_kind, title, is_default) VALUES ($1, 'R1', 'fee_receipt', 'Rival receipt', true) RETURNING id::text`, other).Scan(&otherPrint); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/certificate-templates", "/print-templates"} {
		if r := s.call("GET", p, boss, ""); r.Code != http.StatusOK || strings.Contains(r.Body.String(), "Rival") {
			t.Errorf("%s shows another institute: %d %s", p, r.Code, r.Body)
		}
	}
	cert := `{"code":"BON","title":"Bonafide","body":"{{student.name}}"}`
	prt := `{"code":"R1","documentKind":"fee_receipt","title":"Receipt","isDefault":true}`
	for _, c := range [][3]string{{"GET", "/certificate-templates/" + otherCert, ""}, {"PUT", "/certificate-templates/" + otherCert, cert}, {"DELETE", "/certificate-templates/" + otherCert, ""},
		{"GET", "/print-templates/" + otherPrint, ""}, {"PUT", "/print-templates/" + otherPrint, prt}, {"DELETE", "/print-templates/" + otherPrint, ""}} {
		if r := s.call(c[0], c[1], boss, c[2]); r.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", c[0], c[1], r.Code)
		}
	}
	if r := s.call("POST", "/certificate-templates", boss, cert); r.Code != http.StatusCreated {
		t.Errorf("same code as another institute = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/print-templates", boss, prt); r.Code != http.StatusCreated {
		t.Errorf("own default while another institute has one = %d %s", r.Code, r.Body)
	}
}
