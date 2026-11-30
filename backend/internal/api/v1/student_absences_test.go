package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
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

// TestATeacherSeesOnlyTheAbsencesOfTheirClassSections: the Teacher template grants att.*.* on class sections. A report
// can name an illness, so a teacher assigned to section A lists and reads only the reports of students enrolled in A;
// a report of section B answers 404. Writes follow the same line (A-33): the teacher records, changes and deletes
// reports of section A; changing or deleting a section B report answers 404, and naming a section B student on create
// or when changing a section A report answers 400 studentId not_found. Section B's report is left as it was.
func TestATeacherSeesOnlyTheAbsencesOfTheirClassSections(t *testing.T) {
	s := newAccessStack(t)
	boss, teacher := s.signIn(t, "boss").AccessToken, s.signIn(t, "tina").AccessToken
	mk := func(path, body string) string {
		t.Helper()
		rec := s.call("POST", path, boss, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"Y","name":"Y","startDate":"2026-04-01","endDate":"2027-03-31","isCurrent":true}`)
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	secA, secB := mk("/sections", `{"code":"A","name":"A"}`), mk("/sections", `{"code":"B","name":"B"}`)
	mapA := mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secA))
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secB))
	enrol := func(code, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":"Kid %s","gender":"female","dateOfBirth":"2015-06-01"}`, code, code))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, year, class, sec))
		return kid
	}
	inA, inB := enrol("A1", secA), enrol("B1", secB)
	rep := func(kid, reason string) string {
		return fmt.Sprintf(`{"studentId":%q,"reason":%q,"firstDayAway":"2026-07-01","lastDayAway":"2026-07-02"}`, kid, reason)
	}
	repA, repB := mk("/student-absences", rep(inA, "Fever")), mk("/student-absences", rep(inB, "Hospital stay"))
	if _, err := s.adm.Exec(bg, `INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref)
		SELECT tenant_id, id, 'class_section', $1 FROM users WHERE username = 'tina'`, mapA); err != nil {
		t.Fatal(err)
	}

	rec := s.call("GET", "/student-absences", teacher, "")
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, `"total":1`) || !strings.Contains(body, repA) || strings.Contains(body, repB) || strings.Contains(body, "Hospital stay") {
		t.Errorf("teacher list = %d %s, want only section A's report", rec.Code, body)
	}
	for path, want := range map[string]int{"/student-absences/" + repA: http.StatusOK, "/student-absences/" + repB: http.StatusNotFound} {
		if r := s.call("GET", path, teacher, ""); r.Code != want {
			t.Errorf("teacher GET %s = %d, want %d", path, r.Code, want)
		}
	}
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"PUT", "/student-absences/" + repB, rep(inB, "Changed"), http.StatusNotFound},
		{"DELETE", "/student-absences/" + repB, "", http.StatusNotFound},
		{"POST", "/student-absences", rep(inB, "New"), http.StatusBadRequest},
		{"PUT", "/student-absences/" + repA, rep(inB, "Moved"), http.StatusBadRequest},
		{"PUT", "/student-absences/" + repA, rep(inA, "Changed"), http.StatusOK},
		{"POST", "/student-absences", rep(inA, "New"), http.StatusCreated},
	} {
		r := s.call(c.method, c.path, teacher, c.body)
		if r.Code != c.want || (c.want == http.StatusBadRequest && !strings.Contains(r.Body.String(), `"studentId"`)) {
			t.Errorf("teacher %s %s = %d %s, want %d", c.method, c.path, r.Code, r.Body, c.want)
		}
	}
	var stillA string
	if err := s.adm.QueryRow(bg, `SELECT student_id::text FROM student_absence_reports WHERE id = $1`, repA).Scan(&stillA); err != nil || stillA != inA {
		t.Errorf("section A report moved to %q (err %v), want it kept on %q", stillA, err, inA)
	}
	if r := s.call("DELETE", "/student-absences/"+repA, teacher, ""); r.Code != http.StatusNoContent {
		t.Errorf("teacher DELETE own section report = %d %s, want 204", r.Code, r.Body)
	}
	var reason string
	var live bool
	if err := s.adm.QueryRow(bg, `SELECT reason, deleted_at IS NULL FROM student_absence_reports WHERE id = $1`, repB).Scan(&reason, &live); err != nil || reason != "Hospital stay" || !live {
		t.Errorf("section B report after the teacher's calls: reason %q, live %v, err %v", reason, live, err)
	}
	// the screen stays offered to the teacher (NarrowScope class_section)
	if body := s.get("/me/access", teacher).Body.String(); !strings.Contains(body, `"student_absences"`) {
		t.Errorf("teacher screens miss student_absences: %s", body)
	}
}
