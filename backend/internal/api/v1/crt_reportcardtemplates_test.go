package apiv1_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// roleUser makes an active user holding the institute's role with code role (provisioned from the role templates).
func (s accessStack) roleUser(t *testing.T, name, role string) string {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, name, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2::uuid, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
		t.Fatal(err)
	}
	return s.signIn(t, name).AccessToken
}

// TestReportCardTemplatesFollowThePermissionMatrix: the Registrar and the Principal manage report card templates; a
// Teacher reads them (school data) but is refused every write; the Accountant, a Parent, a Student and a user with no
// role are refused everything. Copy needs the create permission. Every change is audited.
func TestReportCardTemplatesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	clerk, pria, tina, acct, nobody := s.signIn(t, "clerk").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	parent, student := s.roleUser(t, "rcparent", "parent"), s.roleUser(t, "rcstudent", "student")

	body := `{"code":"RC1","title":"Term Report","showAttendance":true,"showGradeLegend":true,"signatures":["class_teacher","principal","class_teacher"],` +
		`"classTeacherBlankLine":true,"marksHeading":"Scholastic Areas","coScholasticHeading":"Co-Scholastic Areas","footerNote":"Marks < 33 need a re-test."}`
	rec := s.call("POST", "/report-card-templates", clerk, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("registrar create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Status                       string
		ClassID                          *string `json:"classId"`
		TermIds, TermCodes, Signatures   []string
		ShowAttendance, ShowStudentPhoto bool
	}](t, rec)
	if got.Status != "active" || got.ClassID != nil || got.TermIds == nil || len(got.TermIds) != 0 || !got.ShowAttendance || got.ShowStudentPhoto ||
		strings.Join(got.Signatures, ",") != "class_teacher,principal" {
		t.Errorf("created = %+v", got)
	}
	one := "/report-card-templates/" + got.ID
	copyBody := `{"code":"RC1B"}`

	reads := [][3]string{{"GET", "/report-card-templates", ""}, {"GET", one, ""}, {"GET", "/report-card-templates/signature-options", ""}}
	writes := [][3]string{{"POST", "/report-card-templates", body}, {"PUT", one, body}, {"DELETE", one, ""}, {"POST", one + "/copy", copyBody}}
	for name, tok := range map[string]string{"accountant": acct, "parent": parent, "student": student, "nobody": nobody} {
		for _, o := range append(append([][3]string{}, reads...), writes...) {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, o := range reads {
		if r := s.call(o[0], o[1], tina, ""); r.Code != http.StatusOK {
			t.Errorf("teacher GET %s = %d %s", o[1], r.Code, r.Body)
		}
	}
	for _, o := range writes {
		if r := s.call(o[0], o[1], tina, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("teacher %s %s = %d, want 403", o[0], o[1], r.Code)
		}
	}
	if r := s.call("PUT", one, pria, strings.Replace(body, "Term Report", "Annual Report", 1)); r.Code != http.StatusOK {
		t.Errorf("principal edit = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", one+"/copy", pria, `{"code":"RC2","title":"Half-yearly Report"}`); r.Code != http.StatusCreated {
		t.Errorf("principal copy = %d %s", r.Code, r.Body)
	}

	opts := decode[struct {
		Items []struct{ Code, Label string }
	}](t, s.call("GET", "/report-card-templates/signature-options", tina, ""))
	if len(opts.Items) != 4 || opts.Items[0].Code != "class_teacher" || opts.Items[0].Label == "" {
		t.Errorf("signature options = %+v", opts.Items)
	}

	if r := s.call("DELETE", one, clerk, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("GET", one, clerk, ""); r.Code != http.StatusNotFound {
		t.Errorf("get deleted = %d", r.Code)
	}
	if r := s.call("POST", one+"/copy", clerk, copyBody); r.Code != http.StatusNotFound {
		t.Errorf("copy deleted = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'report_card_template' AND action IN ('report_card_templates.create', 'report_card_templates.update', 'report_card_templates.delete')`).Scan(&n)
	if n != 4 {
		t.Errorf("audit rows = %d, want 4 (create, update, copy, delete)", n)
	}
}

// TestReportCardTemplateRules: class and terms must be live records of the institute and the terms of one year; a
// class filter also returns the all-class templates; copies keep every setting under a new code; codes are unique
// per institute ignoring case; text is plain; the field rules hold, also in the database.
func TestReportCardTemplateRules(t *testing.T) {
	s := newAccessStack(t)
	clerk := s.signIn(t, "clerk").AccessToken
	var year, other, t1, t2, t3, cls, cls2 string
	q := func(dst *string, sql string, args ...any) {
		t.Helper()
		if err := s.adm.QueryRow(bg, sql, append([]any{s.tenantID}, args...)...).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	q(&year, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'RCY1', 'RC year 1', '2031-04-01', '2032-03-31') RETURNING id::text`)
	q(&other, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'RCY2', 'RC year 2', '2032-04-01', '2033-03-31') RETURNING id::text`)
	q(&t2, `INSERT INTO academic_terms (tenant_id, year_id, code, title, start_date, end_date) VALUES ($1, $2, 'T2', 'Term 2', '2031-10-01', '2032-03-31') RETURNING id::text`, year)
	q(&t1, `INSERT INTO academic_terms (tenant_id, year_id, code, title, start_date, end_date) VALUES ($1, $2, 'T1', 'Term 1', '2031-04-01', '2031-09-30') RETURNING id::text`, year)
	q(&t3, `INSERT INTO academic_terms (tenant_id, year_id, code, title, start_date, end_date) VALUES ($1, $2, 'N1', 'Next 1', '2032-04-01', '2032-09-30') RETURNING id::text`, other)
	q(&cls, `INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'RC-X', 'Class X') RETURNING id::text`)
	q(&cls2, `INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'RC-IX', 'Class IX') RETURNING id::text`)

	full := `{"code":"X-T","title":"Class X Terms","classId":"` + cls + `","termIds":["` + t2 + `","` + t1 + `"],"showBoardLogo":true,"signatures":["principal"],"printDigitalSignatures":true,"nonScholasticHeading":"Discipline","status":"inactive"}`
	rec := s.call("POST", "/report-card-templates", clerk, full)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	type tmpl struct {
		ID, Code, Title, Status        string
		ClassCode                      *string
		TermIds, TermCodes, Signatures []string
		ShowBoardLogo                  bool
		PrintDigitalSigs               bool `json:"printDigitalSignatures"`
		NonScholasticHeading           *string
	}
	src := decode[tmpl](t, rec)
	if src.ClassCode == nil || !src.ShowBoardLogo || !src.PrintDigitalSigs || *src.ClassCode != "RC-X" || strings.Join(src.TermCodes, ",") != "T1,T2" || len(src.TermIds) != 2 || src.TermIds[0] != t1 {
		t.Errorf("created = %+v", src)
	}
	if r := s.call("POST", "/report-card-templates", clerk, `{"code":"ALL","title":"Every class"}`); r.Code != http.StatusCreated {
		t.Fatalf("all-class = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/report-card-templates", clerk, `{"code":"IX","title":"Class IX","classId":"`+cls2+`"}`); r.Code != http.StatusCreated {
		t.Fatalf("class IX = %d %s", r.Code, r.Body)
	}
	list := decode[struct{ Items []tmpl }](t, s.call("GET", "/report-card-templates?classId="+cls+"&sort=code", clerk, ""))
	if len(list.Items) != 2 || list.Items[0].Code != "ALL" || list.Items[1].Code != "X-T" {
		t.Errorf("class filter = %+v", list.Items)
	}

	// copy keeps every setting; an empty title keeps the source's
	cp := decode[tmpl](t, s.call("POST", "/report-card-templates/"+src.ID+"/copy", clerk, `{"code":"X-T2","title":" "}`))
	if cp.ID == src.ID || cp.Code != "X-T2" || cp.Title != src.Title || cp.Status != "inactive" || !cp.ShowBoardLogo || !cp.PrintDigitalSigs ||
		strings.Join(cp.TermIds, ",") != strings.Join(src.TermIds, ",") || strings.Join(cp.Signatures, ",") != "principal" || cp.NonScholasticHeading == nil {
		t.Errorf("copy = %+v, source %+v", cp, src)
	}
	r := s.call("POST", "/report-card-templates/"+src.ID+"/copy", clerk, `{"code":"x-t"}`)
	if v := decode[validationBody](t, r); r.Code != http.StatusBadRequest || len(v.Errors) != 1 || v.Errors[0].Field != "code" || v.Errors[0].Code != "duplicate" {
		t.Errorf("copy to a used code = %d %s", r.Code, r.Body)
	}

	// a deleted term drops out of responses; a deleted class cannot be chosen; a class in use cannot be deleted
	if _, err := s.adm.Exec(bg, `UPDATE academic_terms SET deleted_at = now() WHERE id = $1`, t2); err != nil {
		t.Fatal(err)
	}
	if g := decode[tmpl](t, s.call("GET", "/report-card-templates/"+src.ID, clerk, "")); strings.Join(g.TermCodes, ",") != "T1" || len(g.TermIds) != 1 {
		t.Errorf("after term delete = %+v", g)
	}
	if r := s.call("DELETE", "/classes/"+cls, s.signIn(t, "boss").AccessToken, ""); r.Code != http.StatusConflict {
		t.Errorf("delete class in use = %d %s", r.Code, r.Body)
	}
	if _, err := s.adm.Exec(bg, `UPDATE classes SET deleted_at = now() WHERE id = $1`, cls2); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct{ body, field, code string }{
		"deleted class":        {`{"code":"E1","title":"T","classId":"` + cls2 + `"}`, "classId", "not_found"},
		"unknown class":        {`{"code":"E2","title":"T","classId":"00000000-0000-4000-8000-000000000001"}`, "classId", "not_found"},
		"deleted term":         {`{"code":"E3","title":"T","termIds":["` + t2 + `"]}`, "termIds", "not_found"},
		"terms of two years":   {`{"code":"E4","title":"T","termIds":["` + t1 + `","` + t3 + `"]}`, "termIds", "mixed_years"},
		"unknown signer":       {`{"code":"E5","title":"T","signatures":["vice_principal"]}`, "signatures", "invalid_choice"},
		"blank line, no CT":    {`{"code":"E6","title":"T","signatures":["principal"],"classTeacherBlankLine":true}`, "classTeacherBlankLine", "no_class_teacher"},
		"html heading":         {`{"code":"E7","title":"T","marksHeading":"<b>Marks</b>"}`, "marksHeading", "markup_not_allowed"},
		"placeholder in note":  {`{"code":"E8","title":"T","footerNote":"{{student.name}}"}`, "footerNote", "unknown_placeholder"},
		"long heading":         {`{"code":"E9","title":"T","coScholasticHeading":"` + strings.Repeat("a", 101) + `"}`, "coScholasticHeading", "too_long"},
		"empty title":          {`{"code":"E10","title":" "}`, "title", "required"},
		"duplicate code, case": {`{"code":"all","title":"T"}`, "code", "duplicate"},
		"bad status":           {`{"code":"E11","title":"T","status":"draft"}`, "status", "invalid_choice"},
	} {
		r := s.call("POST", "/report-card-templates", clerk, c.body)
		v := decode[validationBody](t, r)
		if r.Code != http.StatusBadRequest || len(v.Errors) != 1 || v.Errors[0].Field != c.field || v.Errors[0].Code != c.code {
			t.Errorf("%s = %d %s, want 400 %s %s", name, r.Code, r.Body, c.field, c.code)
		}
	}
	// the database keeps the rules even when the service is bypassed
	for name, sql := range map[string]string{
		"duplicate code":    `INSERT INTO report_card_templates (tenant_id, code, title) VALUES ($1, 'All', 'Raw')`,
		"unknown signer":    `INSERT INTO report_card_templates (tenant_id, code, title, signatures) VALUES ($1, 'RAW1', 'Raw', '{dean}')`,
		"html footer":       `INSERT INTO report_card_templates (tenant_id, code, title, footer_note) VALUES ($1, 'RAW2', 'Raw', '<script>x</script>')`,
		"blank line, no CT": `INSERT INTO report_card_templates (tenant_id, code, title, class_teacher_blank_line) VALUES ($1, 'RAW3', 'Raw', true)`,
	} {
		if _, err := s.adm.Exec(bg, sql, s.tenantID); err == nil {
			t.Errorf("database accepted %s", name)
		}
	}
	// deleting frees the code
	if r := s.call("DELETE", "/report-card-templates/"+cp.ID, clerk, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete copy = %d", r.Code)
	}
	if r := s.call("POST", "/report-card-templates", clerk, `{"code":"x-t2","title":"Again"}`); r.Code != http.StatusCreated {
		t.Errorf("reuse a deleted code = %d %s", r.Code, r.Body)
	}
}

// TestAnotherInstitutesReportCardTemplatesAreInvisible: another institute's templates never list and cannot be read,
// changed, copied or deleted; its codes, classes and terms do not count here.
func TestAnotherInstitutesReportCardTemplatesAreInvisible(t *testing.T) {
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	var other, otherTpl, otherClass, otherYear, otherTerm string
	for _, c := range []struct {
		dst  *string
		sql  string
		args []any
	}{
		{&other, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`, nil},
		{&otherClass, `INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'RV', 'Rival class') RETURNING id::text`, []any{&other}},
		{&otherYear, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'RVY', 'Rival year', '2031-04-01', '2032-03-31') RETURNING id::text`, []any{&other}},
		{&otherTerm, `INSERT INTO academic_terms (tenant_id, year_id, code, title, start_date, end_date) VALUES ($1, $2, 'RT', 'Rival term', '2031-04-01', '2031-09-30') RETURNING id::text`, []any{&other, &otherYear}},
		{&otherTpl, `INSERT INTO report_card_templates (tenant_id, code, title) VALUES ($1, 'RC1', 'Rival report') RETURNING id::text`, []any{&other}},
	} {
		args := make([]any, len(c.args))
		for i, a := range c.args {
			args[i] = *(a.(*string))
		}
		if err := s.adm.QueryRow(bg, c.sql, args...).Scan(c.dst); err != nil {
			t.Fatal(err)
		}
	}
	if r := s.call("GET", "/report-card-templates", boss, ""); r.Code != http.StatusOK || strings.Contains(r.Body.String(), "Rival") {
		t.Errorf("list shows another institute: %d %s", r.Code, r.Body)
	}
	body := `{"code":"RC1","title":"Report"}`
	one := "/report-card-templates/" + otherTpl
	for _, c := range [][3]string{{"GET", one, ""}, {"PUT", one, body}, {"DELETE", one, ""}, {"POST", one + "/copy", `{"code":"MINE"}`}} {
		if r := s.call(c[0], c[1], boss, c[2]); r.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", c[0], c[1], r.Code)
		}
	}
	if r := s.call("POST", "/report-card-templates", boss, body); r.Code != http.StatusCreated {
		t.Errorf("same code as another institute = %d %s", r.Code, r.Body)
	}
	for field, b := range map[string]string{
		"classId": `{"code":"RC2","title":"T","classId":"` + otherClass + `"}`,
		"termIds": `{"code":"RC3","title":"T","termIds":["` + otherTerm + `"]}`,
	} {
		r := s.call("POST", "/report-card-templates", boss, b)
		if v := decode[validationBody](t, r); r.Code != http.StatusBadRequest || len(v.Errors) != 1 || v.Errors[0].Field != field || v.Errors[0].Code != "not_found" {
			t.Errorf("another institute's %s = %d %s", field, r.Code, r.Body)
		}
	}
}
