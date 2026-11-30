package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestEntranceExamMappingsFollowPermissionsAndRules: a class is mapped to an entrance exam at most once and only while
// active; the mapping shows the exam's year and its optional age criteria. An exam or a class still mapped cannot be
// deleted. The Principal and the Registrar manage mappings, the Teacher only reads (founder answer A-34, migration
// 000082), the Accountant has no access, and another institute's mappings and exams are out of reach.
func TestEntranceExamMappingsFollowPermissionsAndRules(t *testing.T) {
	s := newAccessStack(t)
	boss, principal, registrar, accountant := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	total := func(path string) int {
		t.Helper()
		rec := s.call("GET", path, registrar, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[struct{ Page struct{ Total int } }](t, rec).Page.Total
	}
	year := mk("/academic-years", `{"code":"2027","name":"2027-28","startDate":"2027-04-01","endDate":"2028-03-31"}`)
	class := mk("/classes", `{"code":"I","name":"Class 1","displayOrder":1}`)
	nursery := mk("/classes", `{"code":"NUR","name":"Nursery","displayOrder":0,"status":"inactive"}`)
	classTwo := mk("/classes", `{"code":"II","name":"Class 2","displayOrder":2}`)
	first, second := mk("/entrance-exams", entranceExamBody(year, "")), mk("/entrance-exams", entranceExamBody(year, ""))
	firstCode := decode[struct{ Code string }](t, s.call("GET", "/entrance-exams/"+first, boss, "")).Code
	mapping := func(e, c string) string { return fmt.Sprintf(`{"entranceExamId":%q,"classId":%q}`, e, c) }

	rec := s.call("POST", "/entrance-exam-mappings", principal, mapping(first, class))
	if rec.Code != http.StatusCreated {
		t.Fatalf("map = %d %s", rec.Code, rec.Body)
	}
	m := decode[struct{ ID, EntranceExamCode, YearID, YearName, ClassCode string }](t, rec)
	if m.EntranceExamCode != firstCode || m.YearID != year || m.YearName != "2027-28" || m.ClassCode != "I" {
		t.Errorf("mapping = %+v", m)
	}
	mapURL := "/entrance-exam-mappings/" + m.ID
	deleted := mk("/entrance-exams", entranceExamBody(year, ""))
	if r := s.call("DELETE", "/entrance-exams/"+deleted, boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete exam = %d %s", r.Code, r.Body)
	}
	for name, c := range map[string]struct{ body, code string }{
		"deleted exam":     {mapping(deleted, class), "not_found"},
		"same class twice": {mapping(first, class), "duplicate"},
		"inactive class":   {mapping(first, nursery), "inactive"},
		"unknown exam":     {mapping("00000000-0000-0000-0000-000000000003", class), "not_found"},
		"unknown class":    {mapping(first, "00000000-0000-0000-0000-000000000004"), "not_found"},
	} {
		if r := s.call("POST", "/entrance-exam-mappings", boss, c.body); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), c.code) {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	// the same class may be mapped to another exam: an applicant must pass every exam of their class (founder answer
	// A-34 (b), applied by EXM-04 results and ADM-05 admission)
	mk("/entrance-exam-mappings", mapping(second, class))
	// saving a mapping again keeps working after its class became inactive
	if r := s.call("PUT", "/classes/"+class, boss, `{"code":"I","name":"Class 1","displayOrder":1,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Fatalf("deactivate class = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", mapURL, boss, mapping(first, class)); r.Code != http.StatusOK {
		t.Errorf("resave with an inactive class = %d %s", r.Code, r.Body)
	}
	if c := decode[struct{ ClassCount int }](t, s.call("GET", "/entrance-exams/"+first, boss, "")).ClassCount; c != 1 {
		t.Errorf("class count = %d, want 1", c)
	}
	if n := total("/entrance-exam-mappings?entranceExamId=" + first + "&yearId=" + year + "&classId=" + class); n != 1 {
		t.Errorf("filtered mappings = %d, want 1", n)
	}
	if n := total("/entrance-exam-mappings?q=" + firstCode); n != 1 {
		t.Errorf("searched mappings = %d, want 1", n)
	}

	// an exam or a class still mapped cannot be deleted
	for _, path := range []string{"/entrance-exams/" + first, "/classes/" + class} {
		if r := s.call("DELETE", path, boss, ""); r.Code != http.StatusConflict {
			t.Errorf("delete %s in use = %d, want 409 %s", path, r.Code, r.Body)
		}
	}

	// age criteria: whole months on a date, the date given exactly when an age is, the youngest not above the oldest
	aged := func(e, c, extra string) string {
		return fmt.Sprintf(`{"entranceExamId":%q,"classId":%q%s}`, e, c, extra)
	}
	rec = s.call("POST", "/entrance-exam-mappings", registrar, aged(second, classTwo, `,"minAgeMonths":72,"maxAgeMonths":83,"ageOnDate":"2027-03-31"`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("registrar map with ages = %d %s", rec.Code, rec.Body)
	}
	agedMap := decode[struct {
		ID                         string
		MinAgeMonths, MaxAgeMonths *int
		AgeOnDate                  *string
	}](t, rec)
	if agedMap.MinAgeMonths == nil || *agedMap.MinAgeMonths != 72 || agedMap.MaxAgeMonths == nil || *agedMap.MaxAgeMonths != 83 ||
		agedMap.AgeOnDate == nil || *agedMap.AgeOnDate != "2027-03-31" {
		t.Errorf("aged mapping = %+v", agedMap)
	}
	agedURL := "/entrance-exam-mappings/" + agedMap.ID
	for name, c := range map[string]struct{ extra, code string }{
		"oldest below youngest": {`,"minAgeMonths":48,"maxAgeMonths":47,"ageOnDate":"2027-03-31"`, "below_min"},
		"age without a date":    {`,"minAgeMonths":48`, "required"},
		"date without an age":   {`,"ageOnDate":"2027-03-31"`, "without_age"},
		"age too high":          {`,"maxAgeMonths":361,"ageOnDate":"2027-03-31"`, "maxAgeMonths"},
		"negative age":          {`,"minAgeMonths":-1,"ageOnDate":"2027-03-31"`, "minAgeMonths"},
	} {
		if r := s.call("PUT", agedURL, boss, aged(second, classTwo, c.extra)); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), c.code) {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	rec = s.call("PUT", agedURL, registrar, aged(second, classTwo, `,"minAgeMonths":36`+`,"ageOnDate":"2027-03-31"`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"maxAgeMonths":null`) {
		t.Errorf("registrar update = %d %s", rec.Code, rec.Body)
	}
	if r := s.call("PUT", agedURL, registrar, aged(second, classTwo, "")); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"ageOnDate":null`) {
		t.Errorf("clearing the ages = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", agedURL, registrar, ""); r.Code != http.StatusNoContent {
		t.Errorf("registrar unmap = %d %s", r.Code, r.Body)
	}

	// the Teacher reads and writes nothing; the Accountant has no mapping permission
	teacher := s.signIn(t, "tina").AccessToken
	for _, path := range []string{"/entrance-exam-mappings", mapURL} {
		if r := s.call("GET", path, teacher, ""); r.Code != http.StatusOK {
			t.Errorf("teacher GET %s = %d %s", path, r.Code, r.Body)
		}
	}
	for _, o := range [][3]string{{"POST", "/entrance-exam-mappings", mapping(second, classTwo)}, {"PUT", mapURL, mapping(first, class)}, {"DELETE", mapURL, ""}} {
		if r := s.call(o[0], o[1], teacher, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("teacher %s = %d, want 403", o[0], r.Code)
		}
	}
	for _, path := range []string{"/entrance-exam-mappings", mapURL} {
		if r := s.call("GET", path, accountant, ""); r.Code != http.StatusForbidden {
			t.Errorf("accountant GET %s = %d, want 403", path, r.Code)
		}
	}
	nav, _ := s.access(t, "clerk")
	offered := false
	for _, n := range nav.Workspace.Navigation {
		offered = offered || n.ScreenID == "entrance_exam_mapping"
	}
	if !offered {
		t.Errorf("registrar is not offered the entrance exam mapping screen")
	}

	// another institute's mapping is invisible, even to the Admin, and its exam cannot be mapped to
	var otherExam, otherMap string
	if err := s.adm.QueryRow(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id),
		y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) SELECT id, 'Y', 'Y', '2027-04-01', '2028-03-31' FROM t RETURNING tenant_id, id),
		c AS (INSERT INTO classes (tenant_id, code, name) SELECT id, 'C', 'C' FROM t RETURNING id),
		e AS (INSERT INTO entrance_exams (tenant_id, year_id, title, exam_date, start_time, end_time, max_marks, passing_marks)
			SELECT tenant_id, id, 'Rival test', '2027-01-10', '10:00', '11:00', 40, 10 FROM y RETURNING tenant_id, id),
		m AS (INSERT INTO entrance_exam_classes (tenant_id, entrance_exam_id, class_id) SELECT e.tenant_id, e.id, c.id FROM e, c RETURNING id)
		SELECT e.id::text, m.id::text FROM e, m`).Scan(&otherExam, &otherMap); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/entrance-exam-mappings", boss, ""); strings.Contains(r.Body.String(), otherMap) {
		t.Errorf("mappings show another institute: %s", r.Body)
	}
	for _, o := range [][3]string{{"GET", "/entrance-exam-mappings/" + otherMap, ""}, {"PUT", "/entrance-exam-mappings/" + otherMap, mapping(first, class)}, {"DELETE", "/entrance-exam-mappings/" + otherMap, ""}} {
		if r := s.call(o[0], o[1], boss, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	if r := s.call("POST", "/entrance-exam-mappings", boss, mapping(otherExam, nursery)); r.Code != http.StatusBadRequest {
		t.Errorf("map another institute's exam = %d, want 400", r.Code)
	}

	// removing the mapping frees the exam
	if r := s.call("DELETE", mapURL, principal, ""); r.Code != http.StatusNoContent {
		t.Errorf("unmap = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/entrance-exams/"+first, principal, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete exam = %d %s", r.Code, r.Body)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'entrance_exam_mapping'`).Scan(&n)
	if n < 4 {
		t.Errorf("audit rows = %d, want at least 4", n)
	}
}
