package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type asgFixture struct {
	s                         accessStack
	boss, principal, teacher  string
	year, mapA, mapB, subject string
	teacherID                 string
	kidA, kidB                string
}

// newAsgFixture builds one year with sections A and B of Class 5, a student in each, a subject, and the stock teacher
// (template role: asg.*.* limited to class sections) assigned to section A only.
func newAsgFixture(t *testing.T) asgFixture {
	t.Helper()
	s := newAccessStack(t)
	f := asgFixture{s: s, boss: s.signIn(t, "boss").AccessToken, principal: s.signIn(t, "pria").AccessToken}
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, f.boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	ist, _ := time.LoadLocation("Asia/Kolkata")
	today := time.Now().In(ist)
	d := func(n int) string { return today.AddDate(0, 0, n).Format("2006-01-02") }
	f.year = mk("/academic-years", fmt.Sprintf(`{"code":"AY-NOW","name":"This year","startDate":%q,"endDate":%q}`, d(-200), d(160)))
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	secA := mk("/sections", `{"code":"A","name":"Section A"}`)
	secB := mk("/sections", `{"code":"B","name":"Section B"}`)
	f.mapA = mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, f.year, class, secA))
	f.mapB = mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, f.year, class, secB))
	f.subject = mk("/subjects", `{"code":"MATH","name":"Mathematics","category":"core","area":"mathematics"}`)
	enrol := func(code, name, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, f.year, class, sec))
		return kid
	}
	f.kidA, f.kidB = enrol("R-1", "Asha", secA), enrol("R-2", "Meera", secB)
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&f.teacherID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", f.boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, f.teacherID, f.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	f.teacher = s.signIn(t, "tina").AccessToken
	return f
}

func (f asgFixture) assignment(section, assigned, due, extra string) string {
	return fmt.Sprintf(`{"classSectionId":%q,"subjectId":%q,"teacherId":%q,"title":"Fractions worksheet","assignedOn":%q,"dueOn":%q%s}`,
		section, f.subject, f.teacherID, assigned, due, extra)
}

func (f asgFixture) day(n int) string {
	ist, _ := time.LoadLocation("Asia/Kolkata")
	return time.Now().In(ist).AddDate(0, 0, n).Format("2006-01-02")
}

func (f asgFixture) create(t *testing.T, tok, path, body string) string {
	t.Helper()
	rec := f.s.call("POST", path, tok, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %s = %d %s", path, rec.Code, rec.Body)
	}
	return decode[idBody](t, rec).ID
}

// family signs in a parent or student account holding the stock role of that name.
func (f asgFixture) family(t *testing.T, name, role string) string {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var uid string
	if err := f.s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, f.s.tenantID, name, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, f.s.tenantID, uid, role); err != nil {
		t.Fatal(err)
	}
	return f.s.signIn(t, name).AccessToken
}

// TestAssignmentsFollowThePermissionMatrix: the Admin manages assignments; the Principal reads but is refused every write;
// the Accountant, a user with no role, a parent and a student are refused everything. An assignment is numbered by the
// database, needs a live class section and subject, an active staff member as teacher, a due date not before the
// assigned date and an assigned date inside the year. Every write is audited.
func TestAssignmentsFollowThePermissionMatrix(t *testing.T) {
	f := newAsgFixture(t)
	s := f.s
	body := f.assignment(f.mapA, f.day(-2), f.day(5), `,"maxScore":10,"lifecycle":"published"`)
	rec := s.call("POST", "/assignments", f.boss, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", rec.Code, rec.Body)
	}
	created := decode[struct {
		ID, Code, AssignmentType, Lifecycle, SubjectName, TeacherName, ClassName, SectionName, YearName string
		MaxScore                                                                                        float64
	}](t, rec)
	if created.Code != "ASG-000001" || created.AssignmentType != "homework" || created.Lifecycle != "published" || created.SubjectName != "Mathematics" ||
		created.TeacherName != "tina" || created.ClassName != "Class 5" || created.SectionName != "Section A" || created.MaxScore != 10 {
		t.Errorf("created = %+v", created)
	}
	one := "/assignments/" + created.ID
	others := map[string]string{"accountant": s.signIn(t, "acct").AccessToken, "nobody": s.signIn(t, "nobody").AccessToken,
		"parent": f.family(t, "papa", "parent"), "student": f.family(t, "kiddo", "student")}
	for name, tok := range others {
		for _, o := range [][3]string{{"GET", "/assignments", ""}, {"GET", one, ""}, {"POST", "/assignments", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	if r := s.call("GET", "/assignments", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for _, p := range []string{"/assignments", one} {
		if r := s.call("GET", p, f.principal, ""); r.Code != http.StatusOK {
			t.Errorf("principal GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{{"POST", "/assignments", body}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], f.principal, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("principal %s = %d, want 403", o[0], r.Code)
		}
	}
	unknown := "00000000-0000-0000-0000-000000000000"
	for name, c := range map[string]struct{ body, field string }{
		"due before assigned": {f.assignment(f.mapA, f.day(3), f.day(2), ""), "dueOn"},
		"outside the year":    {f.assignment(f.mapA, f.day(-300), f.day(2), ""), "assignedOn"},
		"unknown section":     {f.assignment(unknown, f.day(0), f.day(2), ""), "classSectionId"},
		"bad type":            {f.assignment(f.mapA, f.day(0), f.day(2), `,"assignmentType":"quiz"`), "assignmentType"},
		"three decimals":      {f.assignment(f.mapA, f.day(0), f.day(2), `,"maxScore":7.125`), "maxScore"},
		"unknown teacher":     {strings.Replace(f.assignment(f.mapA, f.day(0), f.day(2), ""), f.teacherID, unknown, 1), "teacherId"},
		"empty title":         {strings.Replace(f.assignment(f.mapA, f.day(0), f.day(2), ""), "Fractions worksheet", " ", 1), "title"},
	} {
		r := s.call("POST", "/assignments", f.boss, c.body)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"`+c.field+`"`) {
			t.Errorf("%s = %d %s, want 400 on %s", name, r.Code, r.Body, c.field)
		}
	}
	upd := f.assignment(f.mapA, f.day(-2), f.day(7), `,"maxScore":20,"lifecycle":"closed","assignmentType":"project"`)
	if r := s.call("PUT", one, f.boss, upd); r.Code != http.StatusOK {
		t.Errorf("admin update = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/assignments?lifecycle=closed&assignmentType=project&yearId="+f.year, f.principal, ""); decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("filters = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", one, f.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	var writes int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'assignment' AND action IN ('assignments.create','assignments.update','assignments.delete')`).Scan(&writes)
	if writes != 3 {
		t.Errorf("audit rows = %d, want 3", writes)
	}
}

// TestAssignmentsStayInTheTeachersSections: a teacher limited to section A lists, reads, changes and deletes only section
// A's assignments; section B's answer as if they did not exist, and the teacher cannot create for section B or move an
// assignment there. The Admin sees both sections.
func TestAssignmentsStayInTheTeachersSections(t *testing.T) {
	f := newAsgFixture(t)
	s := f.s
	own := f.create(t, f.teacher, "/assignments", f.assignment(f.mapA, f.day(-2), f.day(5), ""))
	other := f.create(t, f.boss, "/assignments", f.assignment(f.mapB, f.day(-2), f.day(5), ""))
	if n := pageTotal(t, s, f.teacher, "/assignments"); n != 1 {
		t.Errorf("teacher sees %d assignments, want 1", n)
	}
	if n := pageTotal(t, s, f.boss, "/assignments"); n != 2 {
		t.Errorf("admin sees %d assignments, want 2", n)
	}
	if r := s.call("GET", "/assignments/"+own, f.teacher, ""); r.Code != http.StatusOK {
		t.Errorf("teacher own assignment = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{
		{"GET", "/assignments/" + other, ""},
		{"PUT", "/assignments/" + other, f.assignment(f.mapB, f.day(-2), f.day(6), "")},
		{"DELETE", "/assignments/" + other, ""},
	} {
		if r := s.call(o[0], o[1], f.teacher, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("teacher %s %s = %d %s, want 404", o[0], o[1], r.Code, r.Body)
		}
	}
	for name, o := range map[string][3]string{
		"create for section B": {"POST", "/assignments", f.assignment(f.mapB, f.day(0), f.day(3), "")},
		"move own to B":        {"PUT", "/assignments/" + own, f.assignment(f.mapB, f.day(-2), f.day(5), "")},
	} {
		r := s.call(o[0], o[1], f.teacher, o[2])
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"classSectionId"`) {
			t.Errorf("%s = %d %s, want 400 on classSectionId", name, r.Code, r.Body)
		}
	}
	if r := s.call("PUT", "/assignments/"+own, f.teacher, f.assignment(f.mapA, f.day(-2), f.day(6), `,"lifecycle":"published"`)); r.Code != http.StatusOK {
		t.Errorf("teacher update own = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/assignments/"+own, f.teacher, ""); r.Code != http.StatusNoContent {
		t.Errorf("teacher delete own = %d %s", r.Code, r.Body)
	}
}

func pageTotal(t *testing.T, s accessStack, tok, path string) int {
	t.Helper()
	r := s.call("GET", path, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, r.Code, r.Body)
	}
	return decode[struct{ Page struct{ Total int } }](t, r).Page.Total
}
