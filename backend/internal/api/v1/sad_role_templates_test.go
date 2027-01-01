package apiv1_test

import (
	"net/http"
	"strings"
	"testing"
)

type grantOut struct{ Permission, Scope string }

type templateOut struct {
	Code           string
	Name           string
	IsAdmin        bool
	IsActive       bool
	InstituteRoles int
	Grants         []grantOut
}

const rtPath = "/platform/role-templates"

func TestOnlyPlatformUsersReachRoleTemplates(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	body := `{"code":"x","name":"X","grants":[]}`
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, rtPath, ""}, {http.MethodPost, rtPath, body}, {http.MethodGet, rtPath + "/admin", ""},
		{http.MethodPut, rtPath + "/teacher", body}, {http.MethodDelete, rtPath + "/teacher", ""},
	} {
		for _, host := range []string{console, alphaHost} {
			want(t, s.do(c.method, host, c.path, admin, c.body), http.StatusUnauthorized, "unauthenticated")
		}
		want(t, s.do(c.method, console, c.path, "", c.body), http.StatusUnauthorized, "unauthenticated")
	}
}

func TestRoleTemplateCrudValidationAndAudit(t *testing.T) {
	s := newUsersStack(t)
	tok := s.platformToken(t)

	rec := s.do(http.MethodGet, console, rtPath, tok, "")
	want(t, rec, http.StatusOK, "")
	list := decode[struct{ Items []templateOut }](t, rec).Items
	if len(list) != 19 || list[0].Code == "" {
		t.Fatalf("list = %d templates", len(list))
	}

	for _, c := range []struct{ body, code string }{
		{`{"code":"Bad Code","name":"X","grants":[]}`, "invalid_code"},
		{`{"code":"lab","name":" ","grants":[]}`, "required"},
		{`{"code":"lab","name":"Lab","grants":[{"permission":"zzz.nothing.view","scope":"tenant"}]}`, "unknown_permission"},
		{`{"code":"lab","name":"Lab","grants":[{"permission":"not a code","scope":"tenant"}]}`, "invalid_permission"},
		{`{"code":"lab","name":"Lab","grants":[{"permission":"aca.*.view","scope":"galaxy"}]}`, "invalid_scope"},
		{`{"code":"lab","name":"Lab","grants":[{"permission":"aca.*.view","scope":"tenant"},{"permission":"aca.*.view","scope":"self"}]}`, "duplicate"},
		{`{"code":"teacher","name":"Again","grants":[]}`, "duplicate"},
	} {
		rec := s.do(http.MethodPost, console, rtPath, tok, c.body)
		want(t, rec, http.StatusBadRequest, "validation_failed")
		if !strings.Contains(rec.Body.String(), `"`+c.code+`"`) {
			t.Fatalf("want %s in %s", c.code, rec.Body)
		}
	}

	rec = s.do(http.MethodPost, console, rtPath, tok, `{"code":"lab_assistant","name":"Lab assistant","grants":[{"permission":"aca.*.view","scope":"tenant"}]}`)
	want(t, rec, http.StatusCreated, "")
	if c := decode[templateOut](t, rec); c.IsAdmin || !c.IsActive || len(c.Grants) != 1 {
		t.Fatalf("created = %+v", c)
	}
	rec = s.do(http.MethodPut, console, rtPath+"/lab_assistant", tok, `{"name":"Lab aide","isActive":false,"grants":[{"permission":"aca.classes.view","scope":"campus"}]}`)
	want(t, rec, http.StatusOK, "")
	if u := decode[templateOut](t, rec); u.Name != "Lab aide" || u.IsActive || u.Grants[0].Permission != "aca.classes.view" || u.Grants[0].Scope != "campus" {
		t.Fatalf("updated = %+v", u)
	}
	want(t, s.do(http.MethodPut, console, rtPath+"/lab_assistant", tok, `{"name":"","grants":[]}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPut, console, rtPath+"/nope", tok, `{"name":"N","grants":[]}`), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, console, rtPath+"/nope", tok, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodDelete, console, rtPath+"/lab_assistant", tok, ""), http.StatusNoContent, "")
	want(t, s.do(http.MethodGet, console, rtPath+"/lab_assistant", tok, ""), http.StatusNotFound, "not_found")

	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'role_template' AND resource_id = 'lab_assistant'
		AND action IN ('role_templates.create', 'role_templates.update', 'role_templates.delete') AND actor_type = 'platform_user'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("audit entries = %d, want 3", n)
	}
}

func TestAdminTemplateIsProtected(t *testing.T) {
	s := newUsersStack(t)
	tok := s.platformToken(t)
	want(t, s.do(http.MethodDelete, console, rtPath+"/admin", tok, ""), http.StatusConflict, "admin_template")
	want(t, s.do(http.MethodPut, console, rtPath+"/admin", tok, `{"name":"Admin","isActive":false,"grants":[{"permission":"*.*.*","scope":"tenant"}]}`), http.StatusConflict, "admin_template")
	want(t, s.do(http.MethodPut, console, rtPath+"/admin", tok, `{"name":"Admin","grants":[{"permission":"aca.*.view","scope":"tenant"}]}`), http.StatusConflict, "admin_template")
	// the name may change, the grants may not
	want(t, s.do(http.MethodPut, console, rtPath+"/admin", tok, `{"name":"Administrator","grants":[{"permission":"*.*.*","scope":"tenant"}]}`), http.StatusOK, "")
	// a second admin template is impossible
	if _, err := s.adm.Exec(bg, `INSERT INTO role_templates (code, name, is_admin) VALUES ('admin2', 'Admin 2', true)`); err == nil {
		t.Fatal("a second admin template was accepted")
	}
}

func TestTemplatesInUseCannotBeDeletedAndChangesReachOnlyNewInstitutes(t *testing.T) {
	s := newUsersStack(t)
	tok := s.platformToken(t)
	// alpha was provisioned from the teacher template: deleting it is refused, deactivating is allowed
	want(t, s.do(http.MethodDelete, console, rtPath+"/teacher", tok, ""), http.StatusConflict, "in_use")
	rec := s.do(http.MethodGet, console, rtPath+"/teacher", tok, "")
	want(t, rec, http.StatusOK, "")
	if decode[templateOut](t, rec).InstituteRoles < 1 {
		t.Fatalf("instituteRoles = %s", rec.Body)
	}

	want(t, s.do(http.MethodPost, console, rtPath, tok, `{"code":"lab_assistant","name":"Lab assistant","grants":[{"permission":"aca.classes.view","scope":"tenant"}]}`), http.StatusCreated, "")
	var before int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_permissions WHERE permission_code = 'aca.classes.view'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, console, "/platform/institutes", tok, newInstituteBody("gamma", "standard", "meena")), http.StatusCreated, "")
	var roles, grants int
	if err := s.adm.QueryRow(bg, `SELECT count(*), (SELECT count(*) FROM role_permissions p WHERE p.role_id = ANY(array_agg(r.id)) AND p.permission_code = 'aca.classes.view')
		FROM roles r JOIN tenants t ON t.id = r.tenant_id WHERE t.code = 'gamma' AND r.template_code = 'lab_assistant'`).Scan(&roles, &grants); err != nil {
		t.Fatal(err)
	}
	if roles != 1 || grants != 1 {
		t.Fatalf("new institute got %d lab roles with %d grants", roles, grants)
	}

	// changing the template leaves the copy in gamma alone
	want(t, s.do(http.MethodPut, console, rtPath+"/lab_assistant", tok, `{"name":"Lab","grants":[{"permission":"aca.academic_years.view","scope":"tenant"}]}`), http.StatusOK, "")
	var still int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_permissions p JOIN roles r ON r.id = p.role_id WHERE r.template_code = 'lab_assistant' AND p.permission_code = 'aca.classes.view'`).Scan(&still); err != nil {
		t.Fatal(err)
	}
	if still != 1 {
		t.Fatalf("an existing institute's role was changed (%d)", still)
	}
	want(t, s.do(http.MethodDelete, console, rtPath+"/lab_assistant", tok, ""), http.StatusConflict, "in_use")
	// a soft-deleted copy still points at the template, so deleting stays refused
	if _, err := s.adm.Exec(bg, `UPDATE roles SET deleted_at = now() WHERE template_code = 'lab_assistant'`); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodDelete, console, rtPath+"/lab_assistant", tok, ""), http.StatusConflict, "in_use")
	if got := decode[templateOut](t, s.do(http.MethodGet, console, rtPath+"/lab_assistant", tok, "")); got.InstituteRoles != 0 {
		t.Fatalf("instituteRoles = %d, want 0 live", got.InstituteRoles)
	}
}
