package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestAttendanceRegistersFollowThePermissionMatrix: the Admin manages registers; a role with only `view` reads but is
// refused every write; a role with create can add but not edit or delete; the Accountant and a user with no role are
// refused everything. A register is numbered by the database, must be on a day inside the year for a class section
// that is mapped that year, and there is one per class section per day.
func TestAttendanceRegistersFollowThePermissionMatrix(t *testing.T) {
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
	viewer := mkUser("cview", "att.attendance_registers.view")
	adder := mkUser("cadd", "att.attendance_registers.view", "att.attendance_registers.create")
	boss, _, accountant, nobody := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken

	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	sec := mk("/sections", `{"code":"A","name":"Section A"}`)
	other := mk("/sections", `{"code":"B","name":"Section B"}`)
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, sec))
	reg := func(sectionID, date string) string {
		return fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q,"attendanceDate":%q}`, year, class, sectionID, date)
	}
	body := reg(sec, "2026-07-01")
	rec := s.call("POST", "/attendance-registers", boss, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", rec.Code, rec.Body)
	}
	created := decode[struct{ ID, Code string }](t, rec)
	if created.Code != "ATR-000001" {
		t.Errorf("code = %q", created.Code)
	}
	id := created.ID
	one := "/attendance-registers/" + id

	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody} {
		for _, o := range [][3]string{{"GET", "/attendance-registers", ""}, {"GET", one, ""}, {"POST", "/attendance-registers", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	if r := s.call("GET", "/attendance-registers", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for _, p := range []string{"/attendance-registers", one} {
		if r := s.call("GET", p, viewer, ""); r.Code != http.StatusOK {
			t.Errorf("viewer GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{{"POST", "/attendance-registers", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], viewer, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("viewer %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("POST", "/attendance-registers", adder, reg(sec, "2026-07-02")); r.Code != http.StatusCreated {
		t.Errorf("adder create = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], adder, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("adder %s = %d, want 403", o[0], r.Code)
		}
	}
	for name, b := range map[string]string{
		"same day twice":        body,
		"date outside the year": reg(sec, "2025-07-01"),
		"section not mapped":    reg(other, "2026-07-03"),
		"bad date":              reg(sec, "01/07/2026"),
	} {
		if r := s.call("POST", "/attendance-registers", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := s.call("PUT", one, boss, reg(sec, "2026-07-05")); r.Code != http.StatusOK {
		t.Errorf("admin update = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/attendance-registers?attendanceDate=2026-07-05", boss, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("date filter = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", one, boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'attendance_register'`).Scan(&n)
	if n < 3 {
		t.Errorf("audit rows = %d, want at least 3", n)
	}
}
