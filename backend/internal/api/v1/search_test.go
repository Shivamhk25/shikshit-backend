package apiv1_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type searchOut struct {
	Groups []struct {
		Type  string `json:"type"`
		Items []struct {
			ID       string  `json:"id"`
			Title    string  `json:"title"`
			Subtitle *string `json:"subtitle"`
			ScreenID *string `json:"screenId"`
		} `json:"items"`
	} `json:"groups"`
}

// ids returns the hit ids of one type ("" type: all) and the response types in order.
func (o searchOut) ids(typ string) []string {
	var out []string
	for _, g := range o.Groups {
		if g.Type == typ {
			for _, it := range g.Items {
				out = append(out, it.ID)
			}
		}
	}
	return out
}

func (o searchOut) types() []string {
	var out []string
	for _, g := range o.Groups {
		out = append(out, g.Type)
	}
	return out
}

func (s accessStack) search(t *testing.T, token, query string) (searchOut, string) {
	t.Helper()
	rec := s.get("/search?"+query, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /search?%s = %d %s", query, rec.Code, rec.Body)
	}
	return decode[searchOut](t, rec), rec.Body.String()
}

// TestSearchFollowsEachTypesOwnAccess: a teacher finds only students and guardians of their class sections, an
// account with no permission finds only screens, personal values are never returned or searched, and the log rows hold
// no query text.
func TestSearchFollowsEachTypesOwnAccess(t *testing.T) {
	s := newAccessStack(t)
	boss, teacher, nobody := s.signIn(t, "boss").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "nobody").AccessToken
	mk := func(path, body string) string {
		rec := s.call("POST", path, boss, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"Y","name":"Y","startDate":"2026-04-01","endDate":"2027-03-31","isCurrent":true}`)
	class := mk("/classes", `{"code":"V","name":"Class Five","displayOrder":5}`)
	secA, secB := mk("/sections", `{"code":"A","name":"A"}`), mk("/sections", `{"code":"B","name":"B"}`)
	mapA := mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secA))
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secB))
	apaar := 1
	student := func(code string) string {
		apaar++
		return mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":"Kid %s","gender":"female","dateOfBirth":"2015-06-01","mobile":"9111111111","apaarId":"12345678901%d"}`, code, code, apaar))
	}
	inA, inB := student("A1"), student("B1")
	mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, inA, year, class, secA))
	mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, inB, year, class, secB))
	gA, gB := mk("/guardians", `{"name":"Parent A","phone":"9000000001","email":"a@example.org"}`), mk("/guardians", `{"name":"Parent B","phone":"9000000002"}`)
	mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, inA, gA))
	mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, inB, gB))
	if _, err := s.adm.Exec(bg, `INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref)
		SELECT tenant_id, id, 'class_section', $1 FROM users WHERE username = 'tina'`, mapA); err != nil {
		t.Fatal(err)
	}
	var logsBefore, auditBefore int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log`).Scan(&logsBefore)
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log`).Scan(&auditBefore)

	// the Admin finds everything, in a fixed group order; each hit names the screen that opens it
	got, _ := s.search(t, boss, "q=kid")
	if ids := got.ids("student"); len(ids) != 2 {
		t.Errorf("admin students = %v", ids)
	}
	if got, _ := s.search(t, boss, "q=class+five"); len(got.ids("class")) != 1 || got.Groups[0].Items[0].ScreenID == nil || *got.Groups[0].Items[0].ScreenID != "classes" {
		t.Errorf("admin class search = %+v", got)
	}
	if got, _ := s.search(t, boss, "q=parent"); len(got.ids("guardian")) != 2 {
		t.Errorf("admin guardians = %+v", got)
	}
	if got, _ := s.search(t, boss, "q=boss"); len(got.ids("staff")) != 1 {
		t.Errorf("admin staff = %+v", got)
	}
	if got, _ := s.search(t, boss, "q=students"); len(got.ids("screen")) == 0 || got.Groups[0].Type != "screen" {
		t.Errorf("admin screens = %+v", got)
	}
	// types narrows the answer; a limit caps each type
	if got, _ := s.search(t, boss, "q=kid&types=class,guardian"); len(got.Groups) != 0 {
		t.Errorf("types=class,guardian for kid = %+v", got)
	}
	if got, _ := s.search(t, boss, "q=kid&limit=1"); len(got.ids("student")) != 1 {
		t.Errorf("limit=1 students = %+v", got)
	}

	// a teacher: only the students and guardians of their own section, whatever the query matches
	got, body := s.search(t, teacher, "q=kid")
	if ids := got.ids("student"); len(ids) != 1 || ids[0] != inA || strings.Contains(body, inB) {
		t.Errorf("teacher students = %v (body %s)", ids, body)
	}
	if got, body := s.search(t, teacher, "q=parent"); len(got.ids("guardian")) != 1 || got.ids("guardian")[0] != gA || strings.Contains(body, gB) {
		t.Errorf("teacher guardians = %s", body)
	}
	if got, _ := s.search(t, teacher, "q=b1"); len(got.Groups) != 0 {
		t.Errorf("teacher found a student outside their section by code: %+v", got)
	}

	// no permission: no record groups at all (not a 403); screens still answer
	if got, _ := s.search(t, nobody, "q=kid"); len(got.Groups) != 0 {
		t.Errorf("no-permission account found %+v", got)
	}
	if got, _ := s.search(t, nobody, "q=home"); strings.Join(got.types(), ",") != "screen" {
		t.Errorf("no-permission account screens = %+v", got)
	}

	// every type needs its own list permission: an account with none finds no class and no staff account either
	for _, q := range []string{"q=class+five", "q=boss", "q=parent"} {
		if got, _ := s.search(t, nobody, q); len(got.Groups) != 0 {
			t.Errorf("no-permission account, %s: %+v", q, got)
		}
	}

	// personal values are neither searched nor returned: phone, email, government id
	for _, q := range []string{"9000000001", "9111111111", "123456789012", "123456789013", "a%40example.org"} {
		if got, _ := s.search(t, boss, "q="+q); len(got.Groups) != 0 {
			t.Errorf("search by %s found %+v", q, got)
		}
	}
	_, body = s.search(t, boss, "q=kid")
	for _, secret := range []string{"9111111111", "123456789012", "123456789013", "2015-06-01", "9000000001"} {
		if strings.Contains(body, secret) {
			t.Errorf("response leaks %s: %s", secret, body)
		}
	}
	// the text typed is not stored: the new log rows hold ids and field names only, and search writes no audit row
	var logs, auditNow, withText int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log`).Scan(&logs)
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log`).Scan(&auditNow)
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE lower(data_access_log::text) ~ 'kid|parent|boss|9000'`).Scan(&withText)
	if logs <= logsBefore || withText != 0 || auditNow != auditBefore {
		t.Errorf("data_access_log rows %d -> %d (rows with text: %d), audit_log %d -> %d", logsBefore, logs, withText, auditBefore, auditNow)
	}
	var perStudent int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE resource_type = 'student' AND resource_id = $1 AND purpose = 'search'`, inB).Scan(&perStudent)
	if perStudent == 0 {
		t.Errorf("the Admin's read of student %s was not logged", inB)
	}

	// input rules
	for _, q := range []string{"q=a", "q=", "", "q=kid&types=nope", "q=kid&limit=11", "q=kid&limit=0", "q=" + strings.Repeat("x", 101)} {
		if rec := s.get("/search?"+q, boss); rec.Code != http.StatusBadRequest {
			t.Errorf("GET /search?%s = %d", q, rec.Code)
		}
	}
	if rec := s.get("/search?q=kid", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a token = %d", rec.Code)
	}

	// module off: the type disappears for everyone
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'stu'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.search(t, s.signIn(t, "boss").AccessToken, "q=kid"); len(got.Groups) != 0 {
		t.Errorf("with stu off, search found %+v", got)
	}
}

// TestSearchStaysInsideTheInstituteAndNeedsTheListPermission: another institute's records never appear, a permission
// for one type opens only that type, and a scope the type cannot apply (campus) leaves it out.
func TestSearchStaysInsideTheInstituteAndNeedsTheListPermission(t *testing.T) {
	s := newUsersStack(t)
	alphaID := s.student(t, "alpha", "OT-1")
	betaID := s.student(t, "beta", "OT-2")
	studentsOnly := s.trUser(t, "stuonly", map[string]string{"stu.students.view": "tenant"})
	classesOnly := s.trUser(t, "clsonly", map[string]string{"aca.classes.view": "tenant"})
	campus := s.trUser(t, "campususer", map[string]string{"stu.students.view": "campus"})
	betaAdmin := s.signIn(t, betaHost, "betaadmin", password)

	find := func(host, tok, q string) searchOut {
		t.Helper()
		rec := s.do(http.MethodGet, host, "/search?q="+url.QueryEscape(q), tok, "")
		want(t, rec, http.StatusOK, "")
		return decode[searchOut](t, rec)
	}
	got := find(alphaHost, studentsOnly, "asha")
	if ids := got.ids("student"); len(ids) != 1 || ids[0] != alphaID {
		t.Errorf("alpha students = %v, want only %s (not beta's %s)", ids, alphaID, betaID)
	}
	if strings.Join(got.types(), ",") != "student" {
		t.Errorf("a students-only account got groups %v", got.types())
	}
	if ids := find(betaHost, betaAdmin, "asha").ids("student"); len(ids) != 1 || ids[0] != betaID {
		t.Errorf("beta students = %v", ids)
	}
	// a permission opens its own type only: the students-only account does not find staff, the classes-only one no staff
	if got := find(alphaHost, studentsOnly, "stuonly"); len(got.Groups) != 0 {
		t.Errorf("a students-only account found staff: %+v", got)
	}
	if got := find(alphaHost, classesOnly, "stuonly"); len(got.Groups) != 0 {
		t.Errorf("a classes-only account found staff: %+v", got)
	}
	if got := find(alphaHost, classesOnly, "asha"); len(got.Groups) != 0 {
		t.Errorf("a classes-only account found students: %+v", got)
	}
	if got := find(alphaHost, campus, "asha"); len(got.ids("student")) != 0 {
		t.Errorf("a campus-scope grant found students: %+v", got)
	}
}
