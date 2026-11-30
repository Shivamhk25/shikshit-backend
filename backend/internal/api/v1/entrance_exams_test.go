package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// entranceExamBody is a valid entrance exam of the year, with extra JSON fields appended.
func entranceExamBody(year, extra string) string {
	return fmt.Sprintf(`{"yearId":%q,"title":"Class 1 admission test","examDate":"2027-01-16","startTime":"09:30","endTime":"11:00","maxMarks":50,"passingMarks":20%s}`, year, extra)
}

// TestEntranceExamsFollowPermissionsAndRules: an entrance exam is numbered by the database, belongs to an academic
// year, ends after it starts and its passing marks do not exceed the maximum; it may be held before the year begins.
// A year with an exam cannot be deleted. The Principal and the Registrar manage exams, the Teacher only reads (founder
// answer A-34, migration 000082), the Accountant has no access, and another institute's exams are invisible.
func TestEntranceExamsFollowPermissionsAndRules(t *testing.T) {
	s := newAccessStack(t)
	boss, principal, registrar, accountant := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken
	rec := s.call("POST", "/academic-years", boss, `{"code":"2027","name":"2027-28","startDate":"2027-04-01","endDate":"2028-03-31"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("year = %d %s", rec.Code, rec.Body)
	}
	year := decode[idBody](t, rec).ID
	exam := func(extra string) string { return entranceExamBody(year, extra) }

	// held in January for the year that begins in April
	rec = s.call("POST", "/entrance-exams", principal, exam(`,"examCentre":" Main hall ","instructions":"Bring two pencils."`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Code, YearID, YearName, StartTime, EndTime string
		ExamCentre                                     *string
	}](t, rec)
	if !strings.HasPrefix(got.Code, "EEX-") || len(got.Code) != 10 || got.YearID != year || got.YearName != "2027-28" || got.StartTime != "09:30" ||
		got.EndTime != "11:00" || got.ExamCentre == nil || *got.ExamCentre != "Main hall" {
		t.Errorf("entrance exam = %+v", got)
	}
	examURL := "/entrance-exams/" + got.ID
	teacher := s.signIn(t, "tina").AccessToken
	rec = s.call("POST", "/entrance-exams", registrar, exam(""))
	if rec.Code != http.StatusCreated {
		t.Fatalf("registrar create = %d %s", rec.Code, rec.Body)
	}
	second := decode[struct{ ID, Code string }](t, rec)
	if second.Code <= got.Code {
		t.Errorf("second exam code %q is not after %q", second.Code, got.Code)
	}

	rec = s.call("POST", "/academic-years", boss, `{"code":"OLD","name":"Old year","startDate":"2020-04-01","endDate":"2021-03-31"}`)
	gone := decode[idBody](t, rec).ID
	if r := s.call("DELETE", "/academic-years/"+gone, boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete year = %d %s", r.Code, r.Body)
	}
	for name, b := range map[string]string{
		"deleted year":          entranceExamBody(gone, ""),
		"end before start":      strings.Replace(exam(""), `"endTime":"11:00"`, `"endTime":"09:00"`, 1),
		"end equals start":      strings.Replace(exam(""), `"endTime":"11:00"`, `"endTime":"09:30"`, 1),
		"no start time":         strings.Replace(exam(""), `"startTime":"09:30"`, `"startTime":""`, 1),
		"bad time":              strings.Replace(exam(""), `"startTime":"09:30"`, `"startTime":"9.30"`, 1),
		"passing above maximum": strings.Replace(exam(""), `"passingMarks":20`, `"passingMarks":51`, 1),
		"no maximum":            strings.Replace(exam(""), `"maxMarks":50`, `"maxMarks":0`, 1),
		"maximum too high":      strings.Replace(exam(""), `"maxMarks":50`, `"maxMarks":1001`, 1),
		"no title":              strings.Replace(exam(""), "Class 1 admission test", " ", 1),
		"unknown year":          entranceExamBody("00000000-0000-0000-0000-000000000002", ""),
		"centre too long":       exam(`,"examCentre":"` + strings.Repeat("x", 201) + `"`),
	} {
		if r := s.call("POST", "/entrance-exams", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := s.call("PUT", examURL, boss, strings.Replace(exam(""), `"passingMarks":20`, `"passingMarks":60`, 1)); r.Code != http.StatusBadRequest ||
		!strings.Contains(r.Body.String(), "above_max") {
		t.Errorf("update with passing above maximum = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/entrance-exams?yearId="+year+"&q=admission", registrar, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 2 {
		t.Errorf("exams of the year = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/academic-years/"+year, boss, ""); r.Code != http.StatusConflict {
		t.Errorf("delete a year with exams = %d, want 409", r.Code)
	}

	// the Teacher reads and writes nothing; the Registrar edits; the Accountant has no entrance exam permission
	if r := s.call("GET", "/entrance-exams?yearId="+year, teacher, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 2 {
		t.Errorf("teacher list = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", examURL, teacher, ""); r.Code != http.StatusOK {
		t.Errorf("teacher get = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"POST", "/entrance-exams", exam("")}, {"PUT", examURL, exam("")}, {"DELETE", examURL, ""}} {
		if r := s.call(o[0], o[1], teacher, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("teacher %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("PUT", examURL, registrar, exam(`,"examCentre":"Library"`)); r.Code != http.StatusOK {
		t.Errorf("registrar update = %d %s", r.Code, r.Body)
	}
	for _, path := range []string{"/entrance-exams", examURL} {
		if r := s.call("GET", path, accountant, ""); r.Code != http.StatusForbidden {
			t.Errorf("accountant GET %s = %d, want 403", path, r.Code)
		}
	}
	nav, _ := s.access(t, "clerk")
	offered := false
	for _, n := range nav.Workspace.Navigation {
		offered = offered || n.ScreenID == "entrance_exams"
	}
	if !offered {
		t.Errorf("registrar is not offered the entrance exams screen")
	}

	// another institute's exam is invisible, even to the Admin
	var other string
	if err := s.adm.QueryRow(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id),
		y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) SELECT id, 'Y', 'Y', '2027-04-01', '2028-03-31' FROM t RETURNING tenant_id, id)
		INSERT INTO entrance_exams (tenant_id, year_id, title, exam_date, start_time, end_time, max_marks, passing_marks)
		SELECT tenant_id, id, 'Rival test', '2027-01-10', '10:00', '11:00', 40, 10 FROM y RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/entrance-exams", boss, ""); strings.Contains(r.Body.String(), "Rival test") {
		t.Errorf("list shows another institute: %s", r.Body)
	}
	for _, o := range [][3]string{{"GET", "/entrance-exams/" + other, ""}, {"PUT", "/entrance-exams/" + other, exam("")}, {"DELETE", "/entrance-exams/" + other, ""}} {
		if r := s.call(o[0], o[1], boss, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}

	if r := s.call("DELETE", examURL, principal, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete exam = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/entrance-exams/"+second.ID, registrar, ""); r.Code != http.StatusNoContent {
		t.Errorf("registrar delete = %d %s", r.Code, r.Body)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'entrance_exam'`).Scan(&n)
	if n < 3 {
		t.Errorf("audit rows = %d, want at least 3", n)
	}
}
