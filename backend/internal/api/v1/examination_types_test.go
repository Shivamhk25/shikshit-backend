package apiv1_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestExaminationTypesFollowThePermissionMatrix: the Principal manages examination types; the Registrar (view only by
// default) lists and reads but is refused every write; the Accountant and a user with no role are refused everything.
// Codes are unique and the weightage is basis points between 0 and 10000.
func TestExaminationTypesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	principal, registrar, accountant, nobody := s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken

	body := `{"code":"UT","name":"Unit test","weightage":2500}`
	rec := s.call("POST", "/examination-types", principal, body)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"weightage":2500`) || !strings.Contains(rec.Body.String(), `"status":"active"`) {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	one := "/examination-types/" + decode[idBody](t, rec).ID

	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody} {
		for _, o := range [][3]string{{"GET", "/examination-types", ""}, {"GET", one, ""}, {"POST", "/examination-types", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, p := range []string{"/examination-types", one} {
		if r := s.call("GET", p, registrar, ""); r.Code != http.StatusOK {
			t.Errorf("registrar GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{{"POST", "/examination-types", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], registrar, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("registrar %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("GET", "/examination-types", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, b := range map[string]string{
		"duplicate code":     `{"code":"ut","name":"Again","weightage":1000}`,
		"weightage too high": `{"code":"X","name":"X","weightage":10001}`,
		"negative weightage": `{"code":"X","name":"X","weightage":-1}`,
		"no name":            `{"code":"X","name":" ","weightage":100}`,
	} {
		if r := s.call("POST", "/examination-types", principal, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := s.call("POST", "/examination-types", principal, `{"code":"FULL","name":"Whole result","weightage":10000}`); r.Code != http.StatusCreated {
		t.Errorf("100%% weightage = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", one, principal, `{"code":"UT","name":"Unit test","weightage":2000,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("update = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/examination-types?status=active", principal, ""); decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("status filter = %s", r.Body)
	}
	if r := s.call("DELETE", one, principal, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'examination_type'`).Scan(&n)
	if n < 4 {
		t.Errorf("audit rows = %d, want at least 4", n)
	}
}
