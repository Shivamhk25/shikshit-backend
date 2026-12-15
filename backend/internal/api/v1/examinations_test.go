package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestExaminationsFollowPermissionsScopeAndRules: an examination belongs to the term's academic year, falls inside the
// term, uses an active type and a class section mapped in that year, and its passing marks do not exceed the maximum.
// The Registrar reads every examination but cannot write; a teacher limited to one class section sees and changes only
// that section's examinations; another institute's examinations are invisible.
func TestExaminationsFollowPermissionsScopeAndRules(t *testing.T) {
	s := newAccessStack(t)
	boss, registrar, accountant := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"2026","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	term := mk("/academic-terms", fmt.Sprintf(`{"yearId":%q,"code":"T1","title":"Term 1","startDate":"2026-04-01","endDate":"2026-09-30"}`, year))
	class := mk("/classes", `{"code":"IX","name":"Class 9","displayOrder":9}`)
	secA, secB, secC := mk("/sections", `{"code":"A","name":"Section A"}`), mk("/sections", `{"code":"B","name":"Section B"}`), mk("/sections", `{"code":"C","name":"Section C"}`)
	mapA := mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secA))
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secB))
	subject := mk("/subjects", `{"code":"MAT","name":"Mathematics","category":"core","area":"mathematics"}`)
	ut := mk("/examination-types", `{"code":"UT","name":"Unit test","weightage":2500}`)
	old := mk("/examination-types", `{"code":"OLD","name":"Old type","weightage":0,"status":"inactive"}`)
	var tina string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE username = 'tina'`).Scan(&tina); err != nil {
		t.Fatal(err)
	}
	// the teacher named on an examination must be assigned to its class section (founder answer A-30 f); tina has section A
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tina, mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	exam := func(sec, date, extra string) string {
		return fmt.Sprintf(`{"title":"Maths unit test 1","examinationTypeId":%q,"termId":%q,"classId":%q,"sectionId":%q,"subjectId":%q,"examDate":%q,"maxMarks":40,"passingMarks":13%s}`,
			ut, term, class, sec, subject, date, extra)
	}
	rec := s.call("POST", "/examinations", boss, exam(secA, "2026-07-10", fmt.Sprintf(`,"teacherId":%q,"startTime":"09:30","endTime":"10:30"`, tina)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, YearID, YearName, StartTime, EndTime, TermTitle, ExaminationTypeCode, SectionCode, SubjectName string
		TeacherName                                                                                        *string
	}](t, rec)
	if got.YearID != year || got.YearName != "2026-27" || got.StartTime != "09:30" || got.EndTime != "10:30" || got.TermTitle != "Term 1" ||
		got.ExaminationTypeCode != "UT" || got.SectionCode != "A" || got.SubjectName != "Mathematics" || got.TeacherName == nil || *got.TeacherName != "tina" {
		t.Errorf("examination = %+v", got)
	}
	inA := "/examinations/" + got.ID
	inB := "/examinations/" + mk("/examinations", exam(secB, "2026-07-11", ""))

	for name, b := range map[string]string{
		"before the term":       exam(secA, "2026-03-31", ""),
		"after the term":        exam(secA, "2026-10-01", ""),
		"passing above maximum": strings.Replace(exam(secA, "2026-07-10", ""), `"passingMarks":13`, `"passingMarks":41`, 1),
		"no maximum":            strings.Replace(exam(secA, "2026-07-10", ""), `"maxMarks":40`, `"maxMarks":0`, 1),
		"end without start":     exam(secA, "2026-07-10", `,"endTime":"10:30"`),
		"end before start":      exam(secA, "2026-07-10", `,"startTime":"10:30","endTime":"10:30"`),
		"bad time":              exam(secA, "2026-07-10", `,"startTime":"9.30"`),
		"section not mapped":    exam(secC, "2026-07-10", ""),
		"inactive type":         strings.Replace(exam(secA, "2026-07-10", ""), ut, old, 1),
		"teacher not staff":     exam(secA, "2026-07-10", `,"teacherId":"00000000-0000-0000-0000-000000000001"`),
		"unknown term":          strings.Replace(exam(secA, "2026-07-10", ""), term, "00000000-0000-0000-0000-000000000002", 1),
		"no title":              strings.Replace(exam(secA, "2026-07-10", ""), "Maths unit test 1", " ", 1),
	} {
		if r := s.call("POST", "/examinations", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	// a type used by an examination cannot be deleted
	if r := s.call("DELETE", "/examination-types/"+ut, boss, ""); r.Code != http.StatusConflict {
		t.Errorf("delete a used type = %d, want 409", r.Code)
	}
	// filters
	if r := s.call("GET", "/examinations?sectionId="+secA+"&yearId="+year, registrar, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("filtered list = %d %s", r.Code, r.Body)
	}

	// the Registrar reads everything and writes nothing; the Accountant has no examinations permission
	if r := s.call("GET", "/examinations", registrar, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 2 {
		t.Errorf("registrar list = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{{"POST", "/examinations", exam(secA, "2026-07-12", "")}, {"PUT", inA, exam(secA, "2026-07-12", "")}, {"DELETE", inA, ""}} {
		if r := s.call(o[0], o[1], registrar, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("registrar %s = %d, want 403", o[0], r.Code)
		}
	}
	if r := s.call("GET", "/examinations", accountant, ""); r.Code != http.StatusForbidden {
		t.Errorf("accountant = %d, want 403", r.Code)
	}

	// the default Teacher role manages examinations on class sections; tina is assigned section A only
	teacher := s.signIn(t, "tina").AccessToken
	if l := decode[struct {
		Items []struct{ SectionCode string }
		Page  struct{ Total int }
	}](t, s.call("GET", "/examinations", teacher, "")); l.Page.Total != 1 || l.Items[0].SectionCode != "A" {
		t.Errorf("teacher list = %+v", l)
	}
	if r := s.call("GET", inA, teacher, ""); r.Code != http.StatusOK {
		t.Errorf("teacher own section GET = %d", r.Code)
	}
	for _, o := range [][3]string{{"GET", inB, ""}, {"PUT", inB, exam(secB, "2026-07-12", "")}, {"PUT", inA, exam(secB, "2026-07-12", "")}, {"DELETE", inB, ""}} {
		want := http.StatusNotFound
		if o[1] == inA {
			want = http.StatusBadRequest // moving one of their papers to another section is refused as an unknown section
		}
		if r := s.call(o[0], o[1], teacher, o[2]); r.Code != want {
			t.Errorf("teacher %s %s = %d, want %d", o[0], o[1], r.Code, want)
		}
	}
	if r := s.call("POST", "/examinations", teacher, exam(secB, "2026-07-12", "")); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "not_mapped") {
		t.Errorf("teacher create in another section = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/examinations", teacher, exam(secA, "2026-07-12", "")); r.Code != http.StatusCreated {
		t.Errorf("teacher create in own section = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", inA, teacher, strings.Replace(exam(secA, "2026-07-10", ""), "Maths unit test 1", "Maths UT 1", 1)); r.Code != http.StatusOK {
		t.Errorf("teacher update own = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", inA, teacher, ""); r.Code != http.StatusNoContent {
		t.Errorf("teacher delete own = %d", r.Code)
	}
	nav, _ := s.access(t, "tina")
	found := false
	for _, n := range nav.Workspace.Navigation {
		found = found || n.ScreenID == "examinations"
	}
	if !found {
		t.Errorf("teacher is not offered the examinations screen")
	}

	// another institute's examination is invisible, even to the Admin
	var other string
	if err := s.adm.QueryRow(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id),
		y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) SELECT id, 'Y', 'Y', '2026-04-01', '2027-03-31' FROM t RETURNING tenant_id, id),
		tm AS (INSERT INTO academic_terms (tenant_id, year_id, code, title, start_date, end_date) SELECT tenant_id, id, 'T', 'T', '2026-04-01', '2026-09-30' FROM y RETURNING tenant_id, id),
		c AS (INSERT INTO classes (tenant_id, code, name) SELECT id, 'C', 'C' FROM t RETURNING id),
		se AS (INSERT INTO sections (tenant_id, code, name) SELECT id, 'S', 'S' FROM t RETURNING id),
		su AS (INSERT INTO subjects (tenant_id, code, name, category, area, credits) SELECT id, 'M', 'M', 'core', 'mathematics', 0 FROM t RETURNING id),
		et AS (INSERT INTO examination_types (tenant_id, code, name, weightage) SELECT id, 'E', 'E', 0 FROM t RETURNING id)
		INSERT INTO examinations (tenant_id, title, examination_type_id, term_id, class_id, section_id, subject_id, exam_date, max_marks, passing_marks)
		SELECT tm.tenant_id, 'Rival paper', et.id, tm.id, c.id, se.id, su.id, '2026-07-01', 50, 20 FROM tm, c, se, su, et RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/examinations", boss, ""); strings.Contains(r.Body.String(), "Rival paper") {
		t.Errorf("list shows another institute: %s", r.Body)
	}
	for _, o := range [][3]string{{"GET", "/examinations/" + other, ""}, {"PUT", "/examinations/" + other, exam(secA, "2026-07-12", "")}, {"DELETE", "/examinations/" + other, ""}} {
		if r := s.call(o[0], o[1], boss, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type = 'examination'`).Scan(&n)
	if n < 5 {
		t.Errorf("audit rows = %d, want at least 5", n)
	}
}
