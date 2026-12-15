package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type annualRow struct {
	StudentID, StudentName, Status string
	ClassName, EnrollmentID        *string
}

type annualPage struct {
	Items []annualRow
	Page  struct{ Total int }
}

// TestAnnualEnrollmentsStatusPerYear (ADM-07): the list shows every active student with the status of their enrollment
// in the chosen year, "not_enrolled" when they have none, keeps a student who left mid-year, leaves out an inactive
// student with no enrollment, equals the summary counts, is audited, never shows another institute's students, and is
// only for tenant-wide adm.annual_enrollments.view (no teacher, no class-section grant, no one without the role).
func TestAnnualEnrollmentsStatusPerYear(t *testing.T) {
	s := newAccessStack(t)
	boss, registrar := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken
	principal, accountant := s.signIn(t, "pria").AccessToken, s.signIn(t, "acct").AccessToken
	teacher, nobody := s.signIn(t, "tina").AccessToken, s.signIn(t, "nobody").AccessToken
	s.addInsightsUser(t, "classviewer", "adm.annual_enrollments.view", "class_section")
	s.addInsightsUser(t, "enrolonly", "adm.annual_enrollments.view", "tenant")
	scoped, only := s.signIn(t, "classviewer").AccessToken, s.signIn(t, "enrolonly").AccessToken

	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	y1 := mk("/academic-years", `{"code":"Y1","name":"2025-26","startDate":"2025-04-01","endDate":"2026-03-31"}`)
	y2 := mk("/academic-years", `{"code":"Y2","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	class, sec := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`), mk("/sections", `{"code":"A","name":"A"}`)
	for _, y := range []string{y1, y2} {
		mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, y, class, sec))
	}
	student := func(code, name, status string) string {
		return mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01","status":%q}`, code, name, status))
	}
	enrol := func(kid, year, status string) {
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q,"status":%q}`, kid, year, class, sec, status))
	}
	asha, ravi, meera, zoya := student("R-1", "Asha", "active"), student("R-2", "Ravi", "active"), student("R-3", "Meera", "active"), student("R-4", "Zoya", "paused")
	student("R-5", "Old", "alumni")
	enrol(asha, y1, "enrolled")
	enrol(asha, y2, "enrolled")
	enrol(ravi, y1, "enrolled") // Ravi has no enrollment for y2 yet
	enrol(meera, y1, "enrolled")
	enrol(meera, y2, "withdrawn")
	enrol(zoya, y2, "enrolled") // paused, but enrolled in y2: shown

	list := func(tok, q string) (annualPage, int) {
		rec := s.call("GET", "/annual-enrollments?"+q, tok, "")
		if rec.Code != 200 {
			return annualPage{}, rec.Code
		}
		return decode[annualPage](t, rec), 200
	}
	byName := func(p annualPage) map[string]string {
		m := map[string]string{}
		for _, r := range p.Items {
			m[r.StudentName] = r.Status
		}
		return m
	}

	for name, tok := range map[string]string{"admin": boss, "registrar": registrar, "principal": principal, "accountant": accountant, "permission only": only} {
		p, code := list(tok, "yearId="+y2)
		if code != 200 {
			t.Errorf("%s = %d", name, code)
			continue
		}
		got := byName(p)
		if len(got) != 4 || got["Asha"] != "enrolled" || got["Ravi"] != "not_enrolled" || got["Meera"] != "withdrawn" || got["Zoya"] != "enrolled" || p.Page.Total != 4 {
			t.Errorf("%s: y2 = %v", name, got)
		}
	}
	for name, tok := range map[string]string{"teacher": teacher, "nobody": nobody, "class-section grant": scoped} {
		if _, code := list(tok, "yearId="+y2); code != http.StatusForbidden {
			t.Errorf("%s list = %d, want 403", name, code)
		}
		if rec := s.call("GET", "/annual-enrollments/summary?yearId="+y2, tok, ""); rec.Code != http.StatusForbidden {
			t.Errorf("%s summary = %d, want 403", name, rec.Code)
		}
	}
	if rec := s.call("GET", "/annual-enrollments?yearId="+y2, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", rec.Code)
	}
	// read only: the permission does not open writes on enrollments
	if rec := s.call("POST", "/student-enrollments", only, "{}"); rec.Code != http.StatusForbidden {
		t.Errorf("permission-only user creating an enrollment = %d, want 403", rec.Code)
	}

	// a deleted enrollment does not count: Zoya (paused) was enrolled in y1 by mistake, then the row was removed
	mistake := mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, zoya, y1, class, sec))
	if rec := s.call("DELETE", "/student-enrollments/"+mistake, boss, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}

	// y1: Zoya was not enrolled and is paused, so she is left out; the alumni student too
	p, _ := list(boss, "yearId="+y1)
	if got := byName(p); len(got) != 3 || got["Asha"] != "enrolled" || got["Zoya"] != "" {
		t.Errorf("y1 = %v", got)
	}

	// filters
	if p, _ := list(boss, "yearId="+y2+"&status=not_enrolled"); len(p.Items) != 1 || p.Items[0].StudentName != "Ravi" || p.Items[0].ClassName != nil || p.Items[0].EnrollmentID != nil {
		t.Errorf("not_enrolled filter: %+v", p)
	}
	if p, _ := list(boss, "yearId="+y2+"&classId="+class+"&status=enrolled"); p.Page.Total != 2 {
		t.Errorf("class + status filter total = %d, want 2", p.Page.Total)
	}
	if p, _ := list(boss, "yearId="+y2+"&q=mee"); len(p.Items) != 1 || p.Items[0].StudentName != "Meera" {
		t.Errorf("search: %+v", p)
	}
	if p, _ := list(boss, "yearId="+y2+"&sort=-studentName&pageSize=2&page=2"); len(p.Items) != 2 || p.Page.Total != 4 || p.Items[0].StudentName != "Meera" {
		t.Errorf("paging and sort: %+v", p)
	}
	for _, q := range []string{"", "yearId=nope", "yearId=" + y2 + "&status=gone", "yearId=" + y2 + "&sort=password", "yearId=" + y2 + "&pageSize=0"} {
		if rec := s.call("GET", "/annual-enrollments?"+q, boss, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%q = %d %s, want 400", q, rec.Code, rec.Body)
		}
	}
	if rec := s.call("GET", "/annual-enrollments?yearId=00000000-0000-0000-0000-000000000001", boss, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "yearId") {
		t.Errorf("unknown year = %d %s", rec.Code, rec.Body)
	}

	// the summary equals the list totals
	rec := s.call("GET", "/annual-enrollments/summary?yearId="+y2, boss, "")
	sum := decode[struct{ Total, Enrolled, Withdrawn, Completed, NotEnrolled int }](t, rec)
	if rec.Code != 200 || sum.Total != 4 || sum.Enrolled != 2 || sum.Withdrawn != 1 || sum.Completed != 0 || sum.NotEnrolled != 1 {
		t.Errorf("summary = %d %s", rec.Code, rec.Body)
	}
	if got := pageTotal(t, s, boss, "/annual-enrollments?yearId="+y2+"&status=enrolled"); got != sum.Enrolled {
		t.Errorf("enrolled list total %d != summary %d", got, sum.Enrolled)
	}

	// another institute's students never appear
	var other string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('annual-rival', 'Rival') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth) VALUES ($1, 'X-1', 'Stranger', 'male', '2015-01-01')`, other); err != nil {
		t.Fatal(err)
	}
	if p, _ := list(boss, "yearId="+y2); p.Page.Total != 4 || byName(p)["Stranger"] != "" {
		t.Errorf("another institute's student leaked: %+v", p)
	}

	// each list read is audited with filters but without the search text; the summary is not
	var n, withText int
	if err := s.adm.QueryRow(bg, `SELECT count(*), count(*) FILTER (WHERE after::text ILIKE '%mee%') FROM audit_log WHERE action = 'annual_enrollments.list' AND tenant_id::text = $1`, s.tenantID).Scan(&n, &withText); err != nil {
		t.Fatal(err)
	}
	if n < 5 || withText != 0 {
		t.Errorf("audit rows = %d (search text in %d), want at least 5 and none with the text", n, withText)
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'annual_enrollments.%' AND action <> 'annual_enrollments.list'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("unexpected audit actions: %d %v", n, err)
	}
}
