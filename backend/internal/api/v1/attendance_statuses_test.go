package apiv1_test

import (
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestAttendanceStatusesFollowThePermissionMatrix: the Admin manages entries; a role with only `view` lists and reads but is
// refused every write; a role with create can add but not edit or delete; other default roles are refused everything.
// Codes are unique, only one status is the default, and a bad category or colour is refused.
func TestAttendanceStatusesFollowThePermissionMatrix(t *testing.T) {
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
	viewer := mkUser("cview", "att.attendance_statuses.view")
	adder := mkUser("cadd", "att.attendance_statuses.view", "att.attendance_statuses.create")
	boss, registrar, accountant, nobody := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken

	body := `{"code":"P","name":"Present","category":"present","color":"#2E7D32","isDefault":true}`
	rec := s.call("POST", "/attendance-statuses", boss, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", rec.Code, rec.Body)
	}
	id := decode[idBody](t, rec).ID
	one := "/attendance-statuses/" + id

	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody} {
		for _, o := range [][3]string{{"GET", "/attendance-statuses", ""}, {"GET", one, ""}, {"POST", "/attendance-statuses", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	// the Registrar holds view only by default: reads, nothing else
	if r := s.call("GET", "/attendance-statuses", registrar, ""); r.Code != http.StatusOK {
		t.Errorf("registrar list = %d", r.Code)
	}
	for _, o := range [][3]string{{"POST", "/attendance-statuses", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], registrar, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("registrar %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("GET", "/attendance-statuses", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for _, p := range []string{"/attendance-statuses", one} {
		if r := s.call("GET", p, viewer, ""); r.Code != http.StatusOK {
			t.Errorf("viewer GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{{"POST", "/attendance-statuses", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], viewer, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("viewer %s = %d, want 403", o[0], r.Code)
		}
	}
	// create but not edit or delete
	if r := s.call("POST", "/attendance-statuses", adder, `{"code":"A","name":"Absent","category":"absent","color":"#C62828"}`); r.Code != http.StatusCreated {
		t.Errorf("adder create = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], adder, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("adder %s = %d, want 403", o[0], r.Code)
		}
	}
	for _, c := range []string{"half_day", "holiday"} {
		if r := s.call("POST", "/attendance-statuses", boss, `{"code":"`+c+`","name":"`+c+`","category":"`+c+`","color":"#546E7A"}`); r.Code != http.StatusCreated {
			t.Errorf("category %s = %d %s", c, r.Code, r.Body)
		}
	}
	// the same code twice is refused, and so is a second default, an unknown category and a bad colour
	for name, b := range map[string]string{
		"duplicate code":   `{"code":"p","name":"Again","category":"present","color":"#2E7D32"}`,
		"second default":   `{"code":"P2","name":"Other","category":"present","color":"#2E7D32","isDefault":true}`,
		"unknown category": `{"code":"X","name":"X","category":"weekend","color":"#2E7D32"}`,
		"bad colour":       `{"code":"X","name":"X","category":"late","color":"green"}`,
		"inactive default": `{"code":"X","name":"X","category":"late","color":"#2E7D32","isDefault":true,"status":"inactive"}`,
	} {
		if r := s.call("POST", "/attendance-statuses", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := s.call("PUT", one, boss, `{"code":"P","name":"Present","category":"present","color":"#2E7D32","status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("admin update = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/attendance-statuses?category=present&status=active", boss, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 0 {
		t.Errorf("filter = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", one, boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'attendance_status'`).Scan(&n)
	if n < 3 {
		t.Errorf("audit rows = %d, want at least 3", n)
	}
}
