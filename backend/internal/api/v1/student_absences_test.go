package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestStudentAbsencesFollowThePermissionMatrix: the Admin manages absence reports; a role with only `view` reads but is
// refused every write; a role with create can add but not edit or delete; the Accountant and a user with no role are
// refused everything. A report is numbered by the database, needs an existing student and a last day that is not
// before the first day. Every list and read is audited.
func TestStudentAbsencesFollowThePermissionMatrix(t *testing.T) {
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
	viewer := mkUser("cview", "att.student_absences.view")
	adder := mkUser("cadd", "att.student_absences.view", "att.student_absences.create")
	boss, accountant, nobody := s.signIn(t, "boss").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken

	rec := s.call("POST", "/students", boss, `{"registrationCode":"R-1","firstName":"Asha","gender":"female","dateOfBirth":"2015-06-01"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup student = %d %s", rec.Code, rec.Body)
	}
	kid := decode[idBody](t, rec).ID
	rep := func(student, first, last string) string {
		return fmt.Sprintf(`{"studentId":%q,"reason":"Fever","firstDayAway":%q,"lastDayAway":%q,"excuseRequested":true,"reportedBy":"Mother"}`, student, first, last)
	}
	body := rep(kid, "2026-07-01", "2026-07-03")
	rec = s.call("POST", "/student-absences", boss, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", rec.Code, rec.Body)
	}
	created := decode[struct{ ID, Code, Stage, StudentName string }](t, rec)
	if created.Code != "ABS-000001" || created.Stage != "reported" || created.StudentName != "Asha" {
		t.Errorf("created = %+v", created)
	}
	one := "/student-absences/" + created.ID

	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody} {
		for _, o := range [][3]string{{"GET", "/student-absences", ""}, {"GET", one, ""}, {"POST", "/student-absences", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	if r := s.call("GET", "/student-absences", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for _, p := range []string{"/student-absences", one} {
		if r := s.call("GET", p, viewer, ""); r.Code != http.StatusOK {
			t.Errorf("viewer GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{{"POST", "/student-absences", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], viewer, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("viewer %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("POST", "/student-absences", adder, rep(kid, "2026-08-01", "2026-08-01")); r.Code != http.StatusCreated {
		t.Errorf("adder create = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], adder, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("adder %s = %d, want 403", o[0], r.Code)
		}
	}
	for name, b := range map[string]string{
		"last day before first": rep(kid, "2026-07-05", "2026-07-04"),
		"unknown student":       rep("00000000-0000-0000-0000-000000000000", "2026-07-01", "2026-07-02"),
		"bad date":              rep(kid, "01/07/2026", "2026-07-02"),
		"empty reason":          fmt.Sprintf(`{"studentId":%q,"reason":" ","firstDayAway":"2026-07-01","lastDayAway":"2026-07-01"}`, kid),
		"bad stage":             fmt.Sprintf(`{"studentId":%q,"reason":"x","firstDayAway":"2026-07-01","lastDayAway":"2026-07-01","stage":"maybe"}`, kid),
	} {
		if r := s.call("POST", "/student-absences", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	upd := fmt.Sprintf(`{"studentId":%q,"reason":"Fever","firstDayAway":"2026-07-01","lastDayAway":"2026-07-04","stage":"excused"}`, kid)
	if r := s.call("PUT", one, boss, upd); r.Code != http.StatusOK {
		t.Errorf("admin update = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/student-absences?stage=excused", boss, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("stage filter = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", one, boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	var writes, reads int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action IN ('student_absences.create','student_absences.update','student_absences.delete')), count(*) FILTER (WHERE action IN ('student_absences.list','student_absences.view')) FROM audit_log WHERE resource_type = 'student_absence'`).Scan(&writes, &reads)
	if writes < 4 || reads < 3 {
		t.Errorf("audit rows: writes = %d (want 4), reads = %d (want at least 3)", writes, reads)
	}
}
