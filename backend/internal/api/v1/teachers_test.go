package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestTeachersFollowThePermissionMatrix (ACA-23): the Principal manages teaching records (see dutyMatrix for everyone
// else), codes and accounts are unique, only live staff accounts can be teachers, another institute's records are
// invisible and every change is audited.
func TestTeachersFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	staff, _ := s.dutyUser(t, "staff1", "teacher")
	body := fmt.Sprintf(`{"code":"T-001","userId":%q,"employeeCode":"E-9","department":"Science","qualification":"B.Ed"}`, staff)
	rec := s.call("POST", "/teachers", pria, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct{ ID, Status, UserName, Department string }](t, rec)
	if got.Status != "active" || got.UserName != "staff1" || got.Department != "Science" {
		t.Errorf("created = %+v", got)
	}
	one := "/teachers/" + got.ID
	s.dutyMatrix(t, "/teachers", one, body, "teachers")

	other, _ := s.dutyUser(t, "staff2", "")
	var student string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, person_type) VALUES ($1, 'kid', 'kid', 'active', 'student') RETURNING id::text`, s.tenantID).Scan(&student); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]string{
		"code taken (any case)":   fmt.Sprintf(`{"code":"t-001","userId":%q}`, other),
		"account already teacher": fmt.Sprintf(`{"code":"T-002","userId":%q}`, staff),
		"employee code taken":     fmt.Sprintf(`{"code":"T-003","userId":%q,"employeeCode":"e-9"}`, other),
		"student login":           fmt.Sprintf(`{"code":"T-004","userId":%q}`, student),
		"unknown account":         `{"code":"T-005","userId":"00000000-0000-0000-0000-000000000001"}`,
		"unknown status":          fmt.Sprintf(`{"code":"T-006","userId":%q,"status":"gone"}`, other),
	} {
		if r := s.call("POST", "/teachers", pria, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, r.Code, r.Body)
		}
	}
	if n := s.dutyTotal(t, "/teachers", pria); n != 1 {
		t.Errorf("teachers = %d, want 1", n)
	}
	if n := s.dutyTotal(t, "/teachers?q=science", pria); n != 1 {
		t.Errorf("search = %d, want 1", n)
	}

	rival := s.dutyRival(t)
	var foreign string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'far', 'far', 'active') RETURNING id::text`, rival).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO teachers (tenant_id, user_id, code) VALUES ($1, $2, 'T-001') RETURNING id::text`, rival, foreign).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	s.dutyNotFoundElsewhere(t, "/teachers/"+foreign, pria, body)
	if r := s.call("POST", "/teachers", pria, fmt.Sprintf(`{"code":"T-007","userId":%q}`, foreign)); r.Code == http.StatusCreated {
		t.Errorf("another institute's account was accepted")
	}

	if r := s.call("DELETE", one, pria, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", r.Code)
	}
	if r := s.call("POST", "/teachers", pria, body); r.Code != http.StatusCreated {
		t.Errorf("code and account are reusable after a delete: %d %s", r.Code, r.Body)
	}
	if n := s.dutyAudit(t, "teacher"); n != 3 {
		t.Errorf("audit rows = %d, want 3 (create, delete, create)", n)
	}
}

// TestTeacherContactIsSensitiveAndAudited: personal phone and email need hrp.staff_contacts.view (Admin, Principal and
// HR manager; not the Teacher or Registrar), and each read is audited without the values.
func TestTeacherContactIsSensitiveAndAudited(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	staff, _ := s.dutyUser(t, "staff1", "teacher")
	rec := s.call("POST", "/teachers", pria, fmt.Sprintf(`{"code":"T-001","userId":%q}`, staff))
	id := decode[struct{ ID string }](t, rec).ID
	path := "/teachers/" + id + "/contact"
	if r := s.call("GET", path, pria, ""); r.Code != http.StatusOK || strings.Contains(r.Body.String(), "9876") {
		t.Fatalf("no profile yet: %d %s", r.Code, r.Body)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO staff_profiles (tenant_id, user_id, personal_phone, personal_email) VALUES ($1, $2, '+919876543210', 'me@example.org')`, s.tenantID, staff); err != nil {
		t.Fatal(err)
	}
	r := s.call("GET", path, pria, "")
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "+919876543210") || !strings.Contains(r.Body.String(), "me@example.org") {
		t.Fatalf("principal read = %d %s", r.Code, r.Body)
	}
	_, hr := s.dutyUser(t, "hrm", "hr_manager")
	if r := s.call("GET", path, hr, ""); r.Code != http.StatusOK {
		t.Errorf("hr manager = %d", r.Code)
	}
	for name, tok := range map[string]string{"teacher": s.signIn(t, "tina").AccessToken, "registrar": s.signIn(t, "clerk").AccessToken, "accountant": s.signIn(t, "acct").AccessToken, "nobody": s.signIn(t, "nobody").AccessToken} {
		if r := s.call("GET", path, tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("GET", path, "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	if r := s.call("GET", "/teachers/00000000-0000-0000-0000-000000000001/contact", pria, ""); r.Code != http.StatusNotFound {
		t.Errorf("unknown teacher = %d", r.Code)
	}
	var n int
	var leaked bool
	if err := s.adm.QueryRow(bg, `SELECT count(*), COALESCE(bool_or(row_to_json(audit_log)::text LIKE '%9876%'), false) FROM audit_log WHERE tenant_id = $1 AND action = 'teachers.contact_view'`, s.tenantID).Scan(&n, &leaked); err != nil {
		t.Fatal(err)
	}
	if n != 3 || leaked {
		t.Errorf("contact audit rows = %d (want 3: two principal reads and one HR read), values leaked = %v", n, leaked)
	}
	// The same reads reach data_access_log with the teacher id and field names, never the values.
	var logged, wrongUser int
	var dump string
	if err := s.adm.QueryRow(bg, `SELECT count(*), count(*) FILTER (WHERE resource_id <> $2 OR user_id IS NULL),
			coalesce(string_agg(row_to_json(d)::text, ' '), '') FROM data_access_log d WHERE tenant_id = $1 AND resource_type = 'teacher'`, s.tenantID, id).Scan(&logged, &wrongUser, &dump); err != nil {
		t.Fatal(err)
	}
	if logged != 3 || wrongUser != 0 {
		t.Errorf("data_access_log rows = %d (want 3), bad rows = %d", logged, wrongUser)
	}
	for _, pii := range []string{"9876", "me@example.org"} {
		if strings.Contains(dump, pii) {
			t.Errorf("data_access_log holds %q", pii)
		}
	}
}
