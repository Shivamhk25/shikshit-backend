package apiv1_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// examWorld is a school year with one class in sections A and B (both mapped), a subject, an examination type and the
// teacher tina, for the founder answer A-30 tests.
type examWorld struct {
	s                                         accessStack
	boss                                      string
	year, term, class, secA, secB, mapA, mapB string
	subject, examType, tina                   string
}

func newExamWorld(t *testing.T) examWorld {
	t.Helper()
	w := examWorld{s: newAccessStack(t)}
	w.boss = w.s.signIn(t, "boss").AccessToken
	w.year = w.mk(t, "/academic-years", `{"code":"2026","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	w.term = w.mk(t, "/academic-terms", fmt.Sprintf(`{"yearId":%q,"code":"T1","title":"Term 1","startDate":"2026-04-01","endDate":"2026-09-30"}`, w.year))
	w.class = w.mk(t, "/classes", `{"code":"IX","name":"Class 9","displayOrder":9}`)
	w.secA, w.secB = w.mk(t, "/sections", `{"code":"A","name":"Section A"}`), w.mk(t, "/sections", `{"code":"B","name":"Section B"}`)
	w.mapA = w.mk(t, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, w.year, w.class, w.secA))
	w.mapB = w.mk(t, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, w.year, w.class, w.secB))
	w.subject = w.mk(t, "/subjects", `{"code":"MAT","name":"Mathematics","category":"core","area":"mathematics"}`)
	w.examType = w.mk(t, "/examination-types", `{"code":"UT","name":"Unit test","weightage":2500}`)
	w.tina = w.userID(t, "tina")
	return w
}

func (w examWorld) mk(t *testing.T, path, body string) string {
	t.Helper()
	rec := w.s.call("POST", path, w.boss, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST %s %s = %d %s", path, body, rec.Code, rec.Body)
	}
	return decode[idBody](t, rec).ID
}

func (w examWorld) userID(t *testing.T, username string) string {
	t.Helper()
	var id string
	if err := w.s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE username = $1`, username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// exam is an examination body in section sec, with extra JSON fields appended.
func (w examWorld) exam(sec, extra string) string {
	return fmt.Sprintf(`{"title":"Maths unit test","examinationTypeId":%q,"termId":%q,"classId":%q,"sectionId":%q,"subjectId":%q,"examDate":"2026-07-10","maxMarks":40,"passingMarks":13%s}`,
		w.examType, w.term, w.class, sec, w.subject, extra)
}

func (w examWorld) assign(t *testing.T, user, mapping string) {
	t.Helper()
	if r := w.s.call("POST", "/scope-assignments", w.boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, user, mapping)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
}

// wantField expects a 400 whose body names the error code (any 400 when code is "").
func wantField(t *testing.T, name string, r *httptest.ResponseRecorder, code string) {
	t.Helper()
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), code) {
		t.Errorf("%s = %d %s, want 400 %s", name, r.Code, r.Body, code)
	}
}

// Founder answer A-30 (a): teachers only view examination types and grade scales (with their bands); the Principal
// still manages them, and teachers still set the examinations of their own sections.
func TestTeachersOnlyViewExaminationTypesAndGradeScales(t *testing.T) {
	w := newExamWorld(t)
	w.assign(t, w.tina, w.mapA)
	principal, teacher := w.s.signIn(t, "pria").AccessToken, w.s.signIn(t, "tina").AccessToken
	scale := w.mk(t, "/grade-scales", `{"code":"S9","name":"Nine point"}`)
	band := w.mk(t, "/grade-scale-bands", fmt.Sprintf(`{"scaleId":%q,"grade":"A1","minPercent":9100,"maxPercent":10000}`, scale))
	typeURL, scaleURL, bandURL := "/examination-types/"+w.examType, "/grade-scales/"+scale, "/grade-scale-bands/"+band
	typeBody, scaleBody := `{"code":"HY","name":"Half-yearly","weightage":3000}`, `{"code":"S5","name":"Five point"}`
	bandBody := fmt.Sprintf(`{"scaleId":%q,"grade":"B1","minPercent":0,"maxPercent":100}`, scale)

	for _, p := range []string{"/examination-types", typeURL, "/grade-scales", scaleURL, "/grade-scale-bands?scaleId=" + scale, bandURL} {
		if r := w.s.call("GET", p, teacher, ""); r.Code != http.StatusOK {
			t.Errorf("teacher GET %s = %d", p, r.Code)
		}
	}
	for _, o := range [][3]string{
		{"POST", "/examination-types", typeBody}, {"PUT", typeURL, typeBody}, {"DELETE", typeURL, ""},
		{"POST", "/grade-scales", scaleBody}, {"PUT", scaleURL, scaleBody}, {"DELETE", scaleURL, ""},
		{"POST", "/grade-scale-bands", bandBody}, {"PUT", bandURL, bandBody}, {"DELETE", bandURL, ""},
	} {
		if r := w.s.call(o[0], o[1], teacher, o[2]); r.Code != http.StatusForbidden {
			t.Errorf("teacher %s %s = %d, want 403", o[0], o[1], r.Code)
		}
	}
	if r := w.s.call("POST", "/examinations", teacher, w.exam(w.secA, "")); r.Code != http.StatusCreated {
		t.Errorf("teacher create an examination of their section = %d %s", r.Code, r.Body)
	}
	if r := w.s.call("POST", "/examination-types", principal, typeBody); r.Code != http.StatusCreated {
		t.Errorf("principal create type = %d %s", r.Code, r.Body)
	}
	if r := w.s.call("POST", "/grade-scales", principal, scaleBody); r.Code != http.StatusCreated {
		t.Errorf("principal create scale = %d %s", r.Code, r.Body)
	}
}

// Founder answer A-30 (d): passing marks of examinations and entrance exams take up to two decimals and stay at most
// the maximum; maximum marks stay whole numbers.
func TestPassingMarksTakeHalfMarks(t *testing.T) {
	w := newExamWorld(t)
	rec := w.s.call("POST", "/examinations", w.boss, strings.Replace(w.exam(w.secA, ""), `"passingMarks":13`, `"passingMarks":32.5`, 1))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"passingMarks":32.5`) {
		t.Fatalf("half marks = %d %s", rec.Code, rec.Body)
	}
	examURL := "/examinations/" + decode[idBody](t, rec).ID
	if r := w.s.call("GET", examURL, w.boss, ""); !strings.Contains(r.Body.String(), `"passingMarks":32.5`) {
		t.Errorf("read back = %s", r.Body)
	}
	if r := w.s.call("PUT", examURL, w.boss, strings.Replace(w.exam(w.secA, ""), `"passingMarks":13`, `"passingMarks":40`, 1)); r.Code != http.StatusOK {
		t.Errorf("passing equal to maximum = %d %s", r.Code, r.Body)
	}
	ee := entranceExamBody(w.year, "")
	rec = w.s.call("POST", "/entrance-exams", w.boss, strings.Replace(ee, `"passingMarks":20`, `"passingMarks":17.25`, 1))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"passingMarks":17.25`) {
		t.Fatalf("entrance exam half marks = %d %s", rec.Code, rec.Body)
	}
	for name, c := range map[string]struct{ path, body, code string }{
		"exam three decimals":          {"/examinations", strings.Replace(w.exam(w.secA, ""), `"passingMarks":13`, `"passingMarks":32.555`, 1), "too_precise"},
		"exam half above maximum":      {"/examinations", strings.Replace(w.exam(w.secA, ""), `"passingMarks":13`, `"passingMarks":40.5`, 1), "above_max"},
		"exam half maximum":            {"/examinations", strings.Replace(w.exam(w.secA, ""), `"maxMarks":40`, `"maxMarks":40.5`, 1), ""},
		"entrance three decimals":      {"/entrance-exams", strings.Replace(ee, `"passingMarks":20`, `"passingMarks":17.125`, 1), "too_precise"},
		"entrance half above maximum":  {"/entrance-exams", strings.Replace(ee, `"passingMarks":20`, `"passingMarks":50.5`, 1), "above_max"},
		"entrance negative half marks": {"/entrance-exams", strings.Replace(ee, `"passingMarks":20`, `"passingMarks":-0.5`, 1), ""},
	} {
		r := w.s.call("POST", c.path, w.boss, c.body)
		wantField(t, name, r, c.code)
	}
}

// Founder answer A-30 (e): an examination type may name a grade scale and an examination may override it; the read
// model shows the scale that applies. Only active scales may be chosen (a row keeps one that later became inactive),
// another institute's scale does not exist, and a scale in use cannot be deleted.
func TestExaminationsShowTheGradeScaleThatApplies(t *testing.T) {
	w := newExamWorld(t)
	nine := w.mk(t, "/grade-scales", `{"code":"S9","name":"Nine point"}`)
	five := w.mk(t, "/grade-scales", `{"code":"S5","name":"Five point"}`)
	old := w.mk(t, "/grade-scales", `{"code":"OLD","name":"Old scale","status":"inactive"}`)
	spare := w.mk(t, "/grade-scales", `{"code":"SP","name":"Spare"}`)
	type scaled struct {
		GradeScaleID, GradeScaleCode, GradeScaleName                            *string
		EffectiveGradeScaleID, EffectiveGradeScaleCode, EffectiveGradeScaleName *string
	}
	is := func(p *string, v string) bool { return (p == nil && v == "") || (p != nil && *p == v) }

	typeURL := "/examination-types/" + w.examType
	typeBody := func(scale string) string {
		return fmt.Sprintf(`{"code":"UT","name":"Unit test","weightage":2500,"gradeScaleId":%q}`, scale)
	}
	rec := w.s.call("PUT", typeURL, w.boss, typeBody(nine))
	if got := decode[scaled](t, rec); rec.Code != http.StatusOK || !is(got.GradeScaleID, nine) || !is(got.GradeScaleCode, "S9") || !is(got.GradeScaleName, "Nine point") {
		t.Fatalf("type with a scale = %d %s", rec.Code, rec.Body)
	}
	plain := w.mk(t, "/examination-types", `{"code":"PR","name":"Practical","weightage":0}`)

	// no override: the type's scale applies
	rec = w.s.call("POST", "/examinations", w.boss, w.exam(w.secA, ""))
	byType := decode[struct {
		ID string
		scaled
	}](t, rec)
	if rec.Code != http.StatusCreated || byType.GradeScaleID != nil || !is(byType.EffectiveGradeScaleID, nine) || !is(byType.EffectiveGradeScaleCode, "S9") || !is(byType.EffectiveGradeScaleName, "Nine point") {
		t.Fatalf("exam using the type's scale = %d %s", rec.Code, rec.Body)
	}
	// an override wins over the type's scale
	rec = w.s.call("POST", "/examinations", w.boss, w.exam(w.secA, fmt.Sprintf(`,"gradeScaleId":%q`, five)))
	override := decode[struct {
		ID string
		scaled
	}](t, rec)
	if rec.Code != http.StatusCreated || !is(override.GradeScaleID, five) || !is(override.GradeScaleCode, "S5") || !is(override.EffectiveGradeScaleID, five) || !is(override.EffectiveGradeScaleName, "Five point") {
		t.Fatalf("exam with an override = %d %s", rec.Code, rec.Body)
	}
	// neither: no scale
	rec = w.s.call("POST", "/examinations", w.boss, strings.Replace(w.exam(w.secA, ""), w.examType, plain, 1))
	if got := decode[scaled](t, rec); rec.Code != http.StatusCreated || got.EffectiveGradeScaleID != nil || got.EffectiveGradeScaleCode != nil {
		t.Errorf("exam without any scale = %d %s", rec.Code, rec.Body)
	}
	// the effective scale follows the type when the type's scale changes
	if r := w.s.call("PUT", typeURL, w.boss, typeBody(spare)); r.Code != http.StatusOK {
		t.Fatalf("change the type's scale = %d %s", r.Code, r.Body)
	}
	if got := decode[scaled](t, w.s.call("GET", "/examinations/"+byType.ID, w.boss, "")); !is(got.EffectiveGradeScaleID, spare) {
		t.Errorf("effective scale after the type changed = %+v", got)
	}
	if got := decode[scaled](t, w.s.call("GET", "/examinations/"+override.ID, w.boss, "")); !is(got.EffectiveGradeScaleID, five) {
		t.Errorf("override after the type changed = %+v", got)
	}

	// only active scales of this institute
	var rival string
	if err := w.s.adm.QueryRow(bg, `WITH t AS (INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id)
		INSERT INTO grade_scales (tenant_id, code, name) SELECT id, 'R', 'Rival scale' FROM t RETURNING id::text`).Scan(&rival); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ method, path, body, code string }{
		"type with an inactive scale":    {"POST", "/examination-types", `{"code":"X1","name":"X","weightage":0,"gradeScaleId":"` + old + `"}`, "inactive"},
		"type with an unknown scale":     {"POST", "/examination-types", `{"code":"X2","name":"X","weightage":0,"gradeScaleId":"00000000-0000-0000-0000-000000000001"}`, "not_found"},
		"type with a rival scale":        {"POST", "/examination-types", `{"code":"X3","name":"X","weightage":0,"gradeScaleId":"` + rival + `"}`, "not_found"},
		"exam with an inactive scale":    {"POST", "/examinations", w.exam(w.secA, `,"gradeScaleId":"`+old+`"`), "inactive"},
		"exam with a rival scale":        {"POST", "/examinations", w.exam(w.secA, `,"gradeScaleId":"`+rival+`"`), "not_found"},
		"exam switched to inactive":      {"PUT", "/examinations/" + override.ID, w.exam(w.secA, `,"gradeScaleId":"`+old+`"`), "inactive"},
		"type switched to an inactive":   {"PUT", typeURL, typeBody(old), "inactive"},
		"exam with a malformed scale id": {"POST", "/examinations", w.exam(w.secA, `,"gradeScaleId":"not-a-uuid"`), ""},
	} {
		r := w.s.call(c.method, c.path, w.boss, c.body)
		wantField(t, name, r, c.code)
	}
	// a row keeps a scale that became inactive after it was chosen
	if r := w.s.call("PUT", "/grade-scales/"+five, w.boss, `{"code":"S5","name":"Five point","status":"inactive"}`); r.Code != http.StatusOK {
		t.Fatalf("make a scale inactive = %d %s", r.Code, r.Body)
	}
	if r := w.s.call("PUT", "/examinations/"+override.ID, w.boss, strings.Replace(w.exam(w.secA, `,"gradeScaleId":"`+five+`"`), "Maths unit test", "Maths UT", 1)); r.Code != http.StatusOK {
		t.Errorf("keep an inactive scale = %d %s", r.Code, r.Body)
	}
	if r := w.s.call("POST", "/examinations", w.boss, w.exam(w.secA, `,"gradeScaleId":"`+five+`"`)); r.Code != http.StatusBadRequest {
		t.Errorf("choose the now inactive scale = %d %s", r.Code, r.Body)
	}

	// a scale used by a live type or examination cannot be deleted; an unused one can
	for name, id := range map[string]string{"used by a type": spare, "used by an examination": five} {
		if r := w.s.call("DELETE", "/grade-scales/"+id, w.boss, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "in_use") {
			t.Errorf("delete a scale %s = %d %s, want 409 in_use", name, r.Code, r.Body)
		}
	}
	if r := w.s.call("DELETE", "/examinations/"+override.ID, w.boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete the examination = %d", r.Code)
	}
	if r := w.s.call("DELETE", "/grade-scales/"+five, w.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete a scale only a deleted examination used = %d %s", r.Code, r.Body)
	}
	if r := w.s.call("DELETE", "/grade-scales/"+nine, w.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete a scale no longer used = %d %s", r.Code, r.Body)
	}
}

// Founder answer A-30 (f): the teacher named on an examination must be assigned to its class section (IAM-03). An
// assignment that starts later counts; one that ended does not, except that an examination keeps the teacher it
// already has on the same class section.
func TestTheExaminationTeacherMustBeAssignedToTheClassSection(t *testing.T) {
	w := newExamWorld(t)
	w.assign(t, w.tina, w.mapA)
	pria := w.userID(t, "pria")
	teacherIs := func(id string) string { return fmt.Sprintf(`,"teacherId":%q`, id) }

	rec := w.s.call("POST", "/examinations", w.boss, w.exam(w.secA, teacherIs(w.tina)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("assigned teacher = %d %s", rec.Code, rec.Body)
	}
	examURL := "/examinations/" + decode[idBody](t, rec).ID
	unnamed := "/examinations/" + w.mk(t, "/examinations", w.exam(w.secA, ""))
	for name, c := range map[string]struct{ method, path, body string }{
		"teacher of another section":  {"POST", "/examinations", w.exam(w.secB, teacherIs(w.tina))},
		"staff with no assignment":    {"POST", "/examinations", w.exam(w.secA, teacherIs(pria))},
		"move the paper to section B": {"PUT", examURL, w.exam(w.secB, teacherIs(w.tina))},
		"name an unassigned teacher":  {"PUT", unnamed, w.exam(w.secA, teacherIs(pria))},
	} {
		r := w.s.call(c.method, c.path, w.boss, c.body)
		wantField(t, name, r, "not_assigned")
		if !strings.Contains(r.Body.String(), "teacherId") {
			t.Errorf("%s: error is not on teacherId: %s", name, r.Body)
		}
	}
	// an assignment that starts next month counts
	if _, err := w.s.adm.Exec(bg, `INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref, starts_at)
		SELECT tenant_id, id, 'class_section', $2, now() + interval '30 days' FROM users WHERE id::text = $1`, pria, w.mapB); err != nil {
		t.Fatal(err)
	}
	if r := w.s.call("POST", "/examinations", w.boss, w.exam(w.secB, teacherIs(pria))); r.Code != http.StatusCreated {
		t.Errorf("teacher assigned from next month = %d %s", r.Code, r.Body)
	}
	// tina's assignment ends: her paper may still be edited, but she cannot be named on another one
	if _, err := w.s.adm.Exec(bg, `UPDATE scope_assignments SET starts_at = now() - interval '2 days', ends_at = now() - interval '1 day'
		WHERE user_id::text = $1`, w.tina); err != nil {
		t.Fatal(err)
	}
	if r := w.s.call("PUT", examURL, w.boss, strings.Replace(w.exam(w.secA, teacherIs(w.tina)), "Maths unit test", "Maths UT", 1)); r.Code != http.StatusOK {
		t.Errorf("edit a paper whose teacher's assignment ended = %d %s", r.Code, r.Body)
	}
	r := w.s.call("PUT", unnamed, w.boss, w.exam(w.secA, teacherIs(w.tina)))
	wantField(t, "name a teacher whose assignment ended", r, "not_assigned")
	if r := w.s.call("PUT", examURL, w.boss, w.exam(w.secA, "")); r.Code != http.StatusOK {
		t.Errorf("remove the teacher = %d %s", r.Code, r.Body)
	}
}
