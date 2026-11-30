package apiv1_test

import (
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestEntityConfigsFollowThePermissionMatrix: the Admin manages entries; a role with only `view` lists and reads but is
// refused every write; a role with create can add but not edit or delete; other default roles are refused everything.
// A code is unique inside its type only, and a type outside the fixed set is refused.
func TestEntityConfigsFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	hash, _ := identity.HashPassword(password)
	mkUser := func(name string, perms ...string) string {
		t.Helper()
		var rid, uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, $2::text, $2::text) RETURNING id::text`, s.tenantID, name).Scan(&rid); err != nil {
			t.Fatal(err)
		}
		for _, p := range perms {
			if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, $3, 'tenant')`, s.tenantID, rid, p); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, name, hash).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
			t.Fatal(err)
		}
		return s.signIn(t, name).AccessToken
	}
	viewer := mkUser("cview", "ten.entity_configs.view")
	adder := mkUser("cadd", "ten.entity_configs.view", "ten.entity_configs.create")
	boss, registrar, principal, teacher := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "tina").AccessToken

	body := `{"configType":"house","code":"RED","name":"Red House","sortOrder":1}`
	rec := s.call("POST", "/entity-configs", boss, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", rec.Code, rec.Body)
	}
	id := decode[idBody](t, rec).ID
	one := "/entity-configs/" + id

	for name, tok := range map[string]string{"registrar": registrar, "principal": principal, "teacher": teacher} {
		for _, o := range [][3]string{{"GET", "/entity-configs", ""}, {"GET", one, ""}, {"POST", "/entity-configs", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	if r := s.call("GET", "/entity-configs", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for _, p := range []string{"/entity-configs", one} {
		if r := s.call("GET", p, viewer, ""); r.Code != http.StatusOK {
			t.Errorf("viewer GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{{"POST", "/entity-configs", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], viewer, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("viewer %s = %d, want 403", o[0], r.Code)
		}
	}
	// create but not edit or delete
	if r := s.call("POST", "/entity-configs", adder, `{"configType":"leave_reason","code":"RED","name":"Same code, other type"}`); r.Code != http.StatusCreated {
		t.Errorf("adder create = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], adder, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("adder %s = %d, want 403", o[0], r.Code)
		}
	}
	// the same code twice in one type is refused; an unknown type is refused
	if r := s.call("POST", "/entity-configs", boss, `{"configType":"house","code":"red","name":"Again"}`); r.Code != http.StatusBadRequest {
		t.Errorf("duplicate code = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/entity-configs", boss, `{"configType":"colour","code":"X","name":"X"}`); r.Code != http.StatusBadRequest {
		t.Errorf("unknown type = %d", r.Code)
	}
	// edit, filter, delete as Admin, and each change is audited
	if r := s.call("PUT", one, boss, `{"configType":"house","code":"RED","name":"Red House","status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("admin update = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/entity-configs?configType=house&status=active", boss, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 0 {
		t.Errorf("filter = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", one, boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'entity_config'`).Scan(&n)
	if n < 3 {
		t.Errorf("audit rows = %d, want at least 3", n)
	}
}
