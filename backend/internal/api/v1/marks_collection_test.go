package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestMarksCollectionFollowsPermissionsScopeAndRules (EXM-01): the permission matrix (granted, denied, wrong scope,
// other tenant, module off), half marks, absent/exempt markers, all-or-nothing and idempotent saves, grade derived at
// read time, the draft lock, and the audit trail.
func TestMarksCollectionFollowsPermissionsScopeAndRules(t *testing.T) {
	w := newExamWorld(t)
	s := w.s
	w.assign(t, w.tina, w.mapA)
	teacher, registrar, accountant, nobody, principal := s.signIn(t, "tina").AccessToken, s.signIn(t, "clerk").AccessToken,
		s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken, s.signIn(t, "pria").AccessToken

	scale := w.mk(t, "/grade-scales", `{"code":"S5","name":"Five point"}`)
	for _, b := range []string{`"grade":"A","minPercent":7500,"maxPercent":10000,"gradePoint":9`, `"grade":"B","minPercent":5000,"maxPercent":7499`} {
		w.mk(t, "/grade-scale-bands", fmt.Sprintf(`{"scaleId":%q,%s}`, scale, b))
	}
	if r := s.call("PUT", "/examination-types/"+w.examType, w.boss, fmt.Sprintf(`{"code":"UT","name":"Unit test","weightage":2500,"gradeScaleId":%q}`, scale)); r.Code != http.StatusOK {
		t.Fatalf("attach scale = %d %s", r.Code, r.Body)
	}
	examA, examB := w.mk(t, "/examinations", w.exam(w.secA, "")), w.mk(t, "/examinations", w.exam(w.secB, ""))
	enrol := func(code, name, sec string) string {
		kid := w.mk(t, "/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2012-06-01"}`, code, name))
		w.mk(t, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, w.year, w.class, sec))
		return kid
	}
	asha, ravi, meena, inB := enrol("R-1", "Asha", w.secA), enrol("R-2", "Ravi", w.secA), enrol("R-3", "Meena", w.secA), enrol("R-4", "Bela", w.secB)

	row := func(id, status, marks string) string {
		if marks != "" {
			marks = `,"marks":` + marks
		}
		return fmt.Sprintf(`{"studentId":%q,"status":%q%s}`, id, status, marks)
	}
	save := func(exam string, rows ...string) string {
		return fmt.Sprintf(`{"examinationId":%q,"rows":[%s]}`, exam, strings.Join(rows, ","))
	}
	url := func(exam string) string { return "/marks-collection?examinationId=" + exam }
	good := save(examA, row(asha, "entered", "32.5"), row(ravi, "absent", ""))
	count := func() (n int) {
		_ = s.adm.QueryRow(bg, `SELECT count(*) FROM exam_marks`).Scan(&n)
		return
	}

	// permission matrix: denied, granted for view only, anonymous
	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody} {
		if r := s.call("GET", url(examA), tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s GET = %d, want 403", name, r.Code)
		}
		if r := s.call("PUT", "/marks-collection", tok, good); r.Code != http.StatusForbidden {
			t.Errorf("%s PUT = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("GET", url(examA), "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	if r := s.call("GET", url(examA), registrar, ""); r.Code != http.StatusOK {
		t.Errorf("registrar (view) GET = %d", r.Code)
	}
	if r := s.call("PUT", "/marks-collection", registrar, good); r.Code != http.StatusForbidden || count() != 0 {
		t.Errorf("registrar (view only) PUT = %d, rows %d, want 403 and none", r.Code, count())
	}
	if r := s.call("GET", "/marks-collection?examinationId=00000000-0000-4000-8000-000000000000", w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("unknown examination = %d, want 404", r.Code)
	}

	// scope: a teacher assigned to section A works there only
	if r := s.call("PUT", "/marks-collection", teacher, good); r.Code != http.StatusOK {
		t.Fatalf("teacher own section PUT = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", url(examB), teacher, ""); r.Code != http.StatusNotFound {
		t.Errorf("unassigned teacher GET = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/marks-collection", teacher, save(examB, row(inB, "entered", "10"))); r.Code != http.StatusNotFound {
		t.Errorf("unassigned teacher PUT = %d, want 404", r.Code)
	}
	if n := count(); n != 2 {
		t.Fatalf("rows after the teacher's saves = %d, want 2", n)
	}
	if r := s.call("PUT", "/marks-collection", principal, save(examB, row(inB, "entered", "10"))); r.Code != http.StatusOK {
		t.Errorf("principal (school-wide) other section PUT = %d %s", r.Code, r.Body)
	}

	// the sheet: marks, derived grade, markers, and students nobody has marked yet
	type sheet struct {
		Examination struct{ MaxMarks int }
		Editable    bool
		Students    []struct {
			Name, State    string
			Status, Grade  *string
			Marks, Percent *float64
		}
	}
	r := s.call("GET", url(examA), teacher, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", r.Code, r.Body)
	}
	sh := decode[sheet](t, r)
	if len(sh.Students) != 3 || !sh.Editable || sh.Examination.MaxMarks != 40 {
		t.Fatalf("sheet = %+v", sh)
	}
	byName := map[string]int{}
	for i, st := range sh.Students {
		byName[st.Name] = i
	}
	a, rv, m := sh.Students[byName["Asha"]], sh.Students[byName["Ravi"]], sh.Students[byName["Meena"]]
	if a.Marks == nil || *a.Marks != 32.5 || a.Percent == nil || *a.Percent != 81.25 || a.Grade == nil || *a.Grade != "A" {
		t.Errorf("Asha = %+v, want 32.5 marks, 81.25 %%, grade A", a)
	}
	if rv.Status == nil || *rv.Status != "absent" || rv.Marks != nil || rv.Grade != nil {
		t.Errorf("Ravi = %+v, want absent without marks or grade", rv)
	}
	if m.Status != nil || m.Marks != nil {
		t.Errorf("Meena = %+v, want nothing saved", m)
	}

	// idempotent: the same rows again change nothing; a new mark updates; an exemption replaces an absence
	type result struct{ Created, Updated, Unchanged int }
	if got := decode[result](t, s.call("PUT", "/marks-collection", teacher, good)); got != (result{0, 0, 2}) {
		t.Errorf("repeat save = %+v, want 2 unchanged", got)
	}
	again := save(examA, row(asha, "entered", "30"), row(ravi, "exempt", ""), row(meena, "entered", "0"))
	if got := decode[result](t, s.call("PUT", "/marks-collection", teacher, again)); got != (result{1, 2, 0}) {
		t.Errorf("changing save = %+v, want 1 created 2 updated", got)
	}

	// validation: nothing is written when any row is wrong (all or nothing), and every problem is named
	wasMarks := func() string {
		var out string
		_ = s.adm.QueryRow(bg, `SELECT string_agg(status || coalesce(marks::text, ''), ',' ORDER BY student_id) FROM exam_marks WHERE examination_id = $1`, examA).Scan(&out)
		return out
	}
	snapshot := wasMarks()
	for name, c := range map[string]struct{ body, code string }{
		"over the maximum":      {save(examA, row(asha, "entered", "20"), row(ravi, "entered", "40.5")), "above_max"},
		"just over the maximum": {save(examA, row(ravi, "entered", "40.01")), "above_max"},
		"three decimals":        {save(examA, row(ravi, "entered", "12.125")), "too_precise"},
		"negative":              {save(examA, row(ravi, "entered", "-1")), "out_of_range"},
		"entered without marks": {save(examA, row(ravi, "entered", "")), "marks_required"},
		"absent with marks":     {save(examA, row(ravi, "absent", "5")), "marks_not_allowed"},
		"unknown status":        {save(examA, row(ravi, "late", "")), "invalid_status"},
		"listed twice":          {save(examA, row(ravi, "entered", "5"), row(ravi, "entered", "6")), "duplicate_student"},
		"student of section B":  {save(examA, row(asha, "entered", "20"), row(inB, "entered", "5")), "not_in_section"},
		"no rows":               {save(examA), "invalid_count"},
	} {
		wantField(t, name, s.call("PUT", "/marks-collection", teacher, c.body), c.code)
	}
	if got := wasMarks(); got != snapshot {
		t.Errorf("a refused save changed marks: %q -> %q", snapshot, got)
	}
	if r := s.call("PUT", "/marks-collection", teacher, save(examA, row(asha, "entered", "40"), row(ravi, "entered", "0.5"))); r.Code != http.StatusOK {
		t.Errorf("full marks and half marks = %d %s", r.Code, r.Body)
	}

	// the exam's own scale overrides the type's; none means no grade
	other := w.mk(t, "/grade-scales", `{"code":"S2","name":"Pass fail"}`)
	w.mk(t, "/grade-scale-bands", fmt.Sprintf(`{"scaleId":%q,"grade":"P","minPercent":0,"maxPercent":10000}`, other))
	if r := s.call("PUT", "/examinations/"+examA, w.boss, w.exam(w.secA, fmt.Sprintf(`,"gradeScaleId":%q`, other))); r.Code != http.StatusOK {
		t.Fatalf("override scale = %d %s", r.Code, r.Body)
	}
	if sh := decode[sheet](t, s.call("GET", url(examA), teacher, "")); sh.Students[byName["Asha"]].Grade == nil || *sh.Students[byName["Asha"]].Grade != "P" {
		t.Errorf("Asha's grade after the override = %+v, want P", sh.Students[byName["Asha"]])
	}

	// audit: every save carries before and after, and the read is logged
	var saves, reads, withBefore int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action = 'marks_collection.save'), count(*) FILTER (WHERE action = 'marks_collection.view'),
		count(*) FILTER (WHERE action = 'marks_collection.save' AND before IS NOT NULL AND before::text <> '{}' AND after IS NOT NULL) FROM audit_log`).Scan(&saves, &reads, &withBefore)
	if saves < 4 || reads < 2 || withBefore < 1 {
		t.Errorf("audit: %d saves, %d reads, %d saves with before and after", saves, reads, withBefore)
	}

	// locked: once a row is past draft (EXM-06 will do that) a save is refused whole and the sheet is not editable
	if _, err := s.adm.Exec(bg, `UPDATE exam_marks SET state = 'approved' WHERE examination_id = $1 AND student_id = $2`, examA, asha); err != nil {
		t.Fatal(err)
	}
	snapshot = wasMarks()
	for _, tok := range []string{teacher, w.boss} {
		if r := s.call("PUT", "/marks-collection", tok, save(examA, row(asha, "entered", "1"), row(ravi, "entered", "2"))); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), `"locked"`) {
			t.Errorf("locked PUT = %d %s, want 409 locked", r.Code, r.Body)
		}
	}
	if got := wasMarks(); got != snapshot {
		t.Errorf("a locked save changed marks: %q -> %q", snapshot, got)
	}
	if sh := decode[sheet](t, s.call("GET", url(examA), teacher, "")); sh.Editable {
		t.Error("a sheet with approved marks is still editable")
	}

	// a deleted examination is closed: 404 for reads and saves
	if r := s.call("DELETE", "/examinations/"+examB, w.boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete exam = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", url(examB), w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted examination GET = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/marks-collection", w.boss, save(examB, row(inB, "entered", "9"))); r.Code != http.StatusNotFound {
		t.Errorf("deleted examination PUT = %d, want 404", r.Code)
	}

	// another institute: its examination is invisible, and row-level security hides its marks
	var rival, rivalExam string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&rival); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `WITH y AS (INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'Y', 'Y', '2026-04-01', '2027-03-31') RETURNING id),
		t AS (INSERT INTO academic_terms (tenant_id, year_id, code, title, start_date, end_date) SELECT $1, id, 'T', 'T', '2026-04-01', '2026-09-30' FROM y RETURNING id),
		c AS (INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'V', 'V') RETURNING id),
		sc AS (INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'A', 'A') RETURNING id),
		sb AS (INSERT INTO subjects (tenant_id, code, name, category, area, credits) VALUES ($1, 'M', 'M', 'core', 'mathematics', 1) RETURNING id),
		et AS (INSERT INTO examination_types (tenant_id, code, name, weightage) VALUES ($1, 'U', 'U', 0) RETURNING id)
		INSERT INTO examinations (tenant_id, title, examination_type_id, term_id, year_id, class_id, section_id, subject_id, exam_date, max_marks, passing_marks)
		SELECT $1, 'Rival paper', et.id, t.id, y.id, c.id, sc.id, sb.id, '2026-07-10', 40, 13 FROM y, t, c, sc, sb, et RETURNING id::text`, rival).Scan(&rivalExam); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", url(rivalExam), w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("other institute's examination GET = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/marks-collection", w.boss, save(rivalExam, row(asha, "entered", "1"))); r.Code != http.StatusNotFound {
		t.Errorf("other institute's examination PUT = %d, want 404", r.Code)
	}
	// a marks row can only point at a student of its own institute (composite tenant key)
	if _, err := s.adm.Exec(bg, `INSERT INTO exam_marks (tenant_id, examination_id, student_id, status) VALUES ($1, $2, $3, 'absent')`, rival, rivalExam, asha); err == nil {
		t.Error("a marks row of one institute accepted another institute's student")
	}

	// module off: an institute without the exm module has no such API (404, as for every module)
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'exm'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", url(examA), w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("module off GET = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/marks-collection", w.boss, again); r.Code != http.StatusNotFound {
		t.Errorf("module off PUT = %d, want 404", r.Code)
	}
}
