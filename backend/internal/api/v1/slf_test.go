package apiv1_test

import (
	"net/http"
	"strings"
	"testing"
)

// slfFixture builds on parentFixture: parent1 is the account of guardian Sunil (asha and ravi), plus "tara", also
// Sunil's, with no enrollment. Asha has middle and last names, an enrollment in the current year and one in a later,
// non-current year; ravi only in a past year (plus a withdrawn and a deleted one in the current year). Attendance and
// Self-service are on. Both parents are linked through POST /parent-links, so they hold the Parent role (A-35).
type slfFixture struct {
	parentFixture
	year map[string]string
}

func (s usersStack) slfFixture(t *testing.T) slfFixture {
	t.Helper()
	f := slfFixture{parentFixture: s.parentFixture(t), year: map[string]string{}}
	alpha := s.tenant["alpha"]
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := s.adm.QueryRow(bg, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.adm.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'att'), ($1, 'slf')`, alpha)
	exec(`UPDATE students SET middle_name = ' Devi ', last_name = 'Rao' WHERE id = $1::uuid`, f.student["asha"])
	exec(`UPDATE students SET admission_date = DATE '2023-04-03', status = 'paused' WHERE id = $1::uuid`, f.student["ravi"])
	f.student["tara"] = one(`INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth)
		VALUES ($1, 'A-4', 'tara', 'male', DATE '2016-01-31') RETURNING id::text`, alpha)
	exec(`INSERT INTO student_guardians (tenant_id, student_id, guardian_id, relation) VALUES ($1, $2::uuid, $3::uuid, 'mother')`,
		alpha, f.student["tara"], f.guardian["sunil"])
	admin := s.signIn(t, alphaHost, "admin", password)
	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent1"], f.guardian["sunil"])), http.StatusOK, "")
	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent2"], f.guardian["kavya"])), http.StatusOK, "")

	for _, y := range []struct {
		code, start, end string
		current          bool
	}{{"2024", "2024-04-01", "2025-03-31", false}, {"2025", "2025-04-01", "2026-03-31", true}, {"2026", "2026-04-01", "2027-03-31", false}} {
		f.year[y.code] = one(`INSERT INTO academic_years (tenant_id, code, name, start_date, end_date, is_current)
			VALUES ($1, $2::text, 'Year ' || $2::text, $3::date, $4::date, $5) RETURNING id::text`, alpha, y.code, y.start, y.end, y.current)
	}
	class := func(code string) string {
		return one(`INSERT INTO classes (tenant_id, code, name) VALUES ($1, $2::text, 'Class ' || $2::text) RETURNING id::text`, alpha, code)
	}
	section := func(code string) string {
		return one(`INSERT INTO sections (tenant_id, code, name) VALUES ($1, $2::text, 'Section ' || $2::text) RETURNING id::text`, alpha, code)
	}
	c4, c5, c6 := class("4"), class("5"), class("6")
	secA, secB := section("A"), section("B")
	enroll := func(student, year, class, section, status string, roll any, deleted bool) {
		t.Helper()
		exec(`INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id, roll_number, status, deleted_at)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::text, $7::text, CASE WHEN $8 THEN now() END)`,
			alpha, f.student[student], f.year[year], class, section, roll, status, deleted)
	}
	enroll("asha", "2025", c5, secB, "enrolled", "12", false)
	enroll("asha", "2026", c6, secB, "enrolled", "3", false)
	enroll("ravi", "2024", c4, secA, "enrolled", nil, false)
	enroll("ravi", "2025", c5, secA, "withdrawn", "9", false)

	status := func(code, name, short, category, color string) string {
		var sh any = short
		if short == "" {
			sh = nil
		}
		return one(`INSERT INTO attendance_statuses (tenant_id, code, name, short_name, category, color)
			VALUES ($1, $2::text, $3::text, $4::text, $5::text, $6::text) RETURNING id::text`, alpha, code, name, sh, category, color)
	}
	present, absent := status("P", "Present", "P", "present", "#2E7D32"), status("A", "Absent", "A", "absent", "#C62828")
	late, holiday := status("L", "Late", "L", "late", "#F9A825"), status("H", "Holiday", "", "holiday", "#5C6BC0")
	register := func(day, class, section string, deleted bool) string {
		return one(`INSERT INTO attendance_registers (tenant_id, year_id, class_id, section_id, attendance_date, deleted_at)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::date, CASE WHEN $6 THEN now() END) RETURNING id::text`,
			alpha, f.year["2025"], class, section, day, deleted)
	}
	// each mark carries the teacher's note "note <day> <section>" except where noted
	mark := func(register, student, status string, early bool, updated string) {
		t.Helper()
		exec(`INSERT INTO attendance_entries (tenant_id, register_id, student_id, status_id, early_checkout, note, updated_at)
			SELECT $1, r.id, $3::uuid, $4::uuid, $5, 'note ' || r.attendance_date::text || ' ' || sec.code, $6::timestamptz
			FROM attendance_registers r JOIN sections sec ON sec.id = r.section_id WHERE r.id = $2::uuid`,
			alpha, register, f.student[student], status, early, updated)
	}
	mark(register("2025-05-31", c5, secB, false), "asha", absent, false, "2025-05-31 09:00+05:30")
	mark(register("2025-06-02", c5, secB, false), "asha", present, false, "2025-06-02 09:00+05:30")
	mark(register("2025-06-03", c5, secB, false), "asha", absent, false, "2025-06-03 09:00+05:30")
	// moved section that day: the later mark (late, on section A) wins over the earlier one (present, on B)
	mark(register("2025-06-04", c5, secA, false), "asha", late, false, "2025-06-04 11:00+05:30")
	mark(register("2025-06-04", c5, secB, false), "asha", present, false, "2025-06-04 09:00+05:30")
	mark(register("2025-06-05", c6, secA, true), "asha", absent, false, "2025-06-05 09:00+05:30") // deleted register
	mark(register("2025-06-30", c5, secB, false), "asha", holiday, true, "2025-06-30 09:00+05:30")
	exec(`UPDATE attendance_entries SET note = NULL WHERE student_id = $1::uuid AND note = 'note 2025-06-30 B'`, f.student["asha"])
	mark(register("2025-07-01", c5, secB, false), "asha", absent, false, "2025-07-01 09:00+05:30")
	mark(register("2025-06-10", c4, secA, false), "ravi", absent, false, "2025-06-10 09:00+05:30")

	absence := func(student, reason, first, last, stage string, deleted bool) {
		t.Helper()
		exec(`INSERT INTO student_absence_reports (tenant_id, student_id, reason, first_day_away, last_day_away, stage, reported_by, note, deleted_at)
			VALUES ($1, $2::uuid, $3::text, $4::date, $5::date, $6::text, 'Grandma Lata', 'private office note', CASE WHEN $7 THEN now() END)`,
			alpha, f.student[student], reason, first, last, stage, deleted)
	}
	absence("asha", "Fever", "2025-05-28", "2025-06-02", "excused", false)
	absence("asha", "Wedding", "2025-06-20", "2025-06-21", "reported", false)
	absence("asha", "Trip", "2025-06-30", "2025-07-03", "not_excused", false)
	absence("asha", "May only", "2025-05-01", "2025-05-31", "reported", false)
	absence("asha", "July only", "2025-07-01", "2025-07-02", "reported", false)
	absence("asha", "Withdrawn report", "2025-06-10", "2025-06-11", "reported", true)
	absence("meera", "Other family", "2025-06-10", "2025-06-11", "reported", false)
	return f
}

type myChildProfileOut struct {
	StudentID, Name, RegistrationCode, Relation, Gender, DateOfBirth, Status string
	AdmissionDate                                                            *string
	Enrollment                                                               *struct {
		YearName, ClassName, SectionName string
		RollNumber                       *string
	}
}

type myCalendarOut struct {
	StudentID, Month string
	Days             []struct {
		Date, StatusName, Category, Color string
		ShortName, Note                   *string
		EarlyCheckout                     bool
	}
	Absences []struct{ Code, Reason, FirstDayAway, LastDayAway, Stage string }
	Summary  struct{ Marked, Present, Absent, Late, Excused, HalfDay, Holiday int }
}

func profilePath(id string) string { return "/me/children/" + id + "/profile" }
func calendarPath(id, month string) string {
	return "/me/attendance-calendar?studentId=" + id + "&month=" + month
}

func (s usersStack) audits(t *testing.T, action, user, student string) int {
	t.Helper()
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = $1 AND actor_id = $2::uuid AND resource_type = 'student' AND resource_id = $3`,
		action, s.ids[user], student).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAParentReadsTheProfileOfTheirOwnChildOnly(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	parent := s.signIn(t, alphaHost, "parent1", password)

	rec := s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), parent, "")
	want(t, rec, http.StatusOK, "")
	p := decode[myChildProfileOut](t, rec)
	if p.StudentID != f.student["asha"] || p.Name != "asha Devi Rao" || p.RegistrationCode != "A-1" || p.Relation != "father" ||
		p.Gender != "female" || p.DateOfBirth != "2015-04-01" || p.Status != "active" || p.AdmissionDate != nil {
		t.Fatalf("profile = %+v", p)
	}
	// the current year's enrollment, not the later non-current one
	if e := p.Enrollment; e == nil || e.YearName != "Year 2025" || e.ClassName != "Class 5" || e.SectionName != "Section B" || e.RollNumber == nil || *e.RollNumber != "12" {
		t.Fatalf("enrollment = %+v", p.Enrollment)
	}
	for _, leak := range []string{"mobile", "Email", "apaar", "remarks", "photo"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("profile carries %q: %s", leak, rec.Body)
		}
	}
	if n := s.audits(t, "slf.child_profile.read", "parent1", f.student["asha"]); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}

	// no live enrollment this year (withdrawn, deleted): the latest live one, with no roll number
	rec = s.do(http.MethodGet, alphaHost, profilePath(f.student["ravi"]), parent, "")
	want(t, rec, http.StatusOK, "")
	p = decode[myChildProfileOut](t, rec)
	if e := p.Enrollment; e == nil || e.YearName != "Year 2024" || e.ClassName != "Class 4" || e.RollNumber != nil {
		t.Fatalf("ravi enrollment = %+v", p.Enrollment)
	}
	if p.AdmissionDate == nil || *p.AdmissionDate != "2023-04-03" || p.Status != "paused" {
		t.Fatalf("ravi = %+v", p)
	}
	// no enrollment at all: null, and the relation of this link
	rec = s.do(http.MethodGet, alphaHost, profilePath(f.student["tara"]), parent, "")
	want(t, rec, http.StatusOK, "")
	if p = decode[myChildProfileOut](t, rec); p.Enrollment != nil || p.Relation != "mother" {
		t.Fatalf("tara = %+v", p)
	}
	if !strings.Contains(rec.Body.String(), `"enrollment":null`) {
		t.Errorf("enrollment must be present as null: %s", rec.Body)
	}

	// another family's child, another institute's child, an unknown id and a malformed id all look the same
	for _, id := range []string{f.student["meera"], f.student["bina"], "6f1c1d1e-0000-4000-8000-000000000000", "not-a-uuid"} {
		want(t, s.do(http.MethodGet, alphaHost, profilePath(id), parent, ""), http.StatusNotFound, "not_found")
	}
	if n := s.audits(t, "slf.child_profile.read", "parent1", f.student["meera"]); n != 0 {
		t.Errorf("a refused read was audited %d times", n)
	}

	// custody: "no access" on Sunil's link to ravi hides ravi from this account
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE id = $1::uuid`, f.link["sunil-ravi"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["ravi"]), parent, ""), http.StatusNotFound, "not_found")

	// staff who are not parents have no children: the Admin gets 404; a user with no role lacks the permission (403)
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), s.signIn(t, alphaHost, "admin", password), ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), s.signIn(t, alphaHost, "plain", password), ""), http.StatusForbidden, "permission_denied")
	// the other parent sees their own child
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["meera"]), s.signIn(t, alphaHost, "parent2", password), ""), http.StatusOK, "")

	// Students module off: nothing
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'stu'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), parent, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), parent, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), "", ""), http.StatusUnauthorized, "")
}

func TestAParentSeesOneMonthOfTheirChildsAttendance(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	parent := s.signIn(t, alphaHost, "parent1", password)

	rec := s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), parent, "")
	want(t, rec, http.StatusOK, "")
	c := decode[myCalendarOut](t, rec)
	if c.StudentID != f.student["asha"] || c.Month != "2025-06" {
		t.Fatalf("calendar = %+v", c)
	}
	var days []string
	for _, d := range c.Days {
		days = append(days, d.Date+":"+d.Category)
	}
	if got := strings.Join(days, " "); got != "2025-06-02:present 2025-06-03:absent 2025-06-04:late 2025-06-30:holiday" {
		t.Fatalf("days = %s (outside the month, deleted registers and the older mark of a day must not appear)", got)
	}
	if d := c.Days[2]; d.StatusName != "Late" || d.ShortName == nil || *d.ShortName != "L" || d.Color != "#F9A825" || d.EarlyCheckout {
		t.Errorf("late day = %+v", d)
	}
	if d := c.Days[3]; d.ShortName != nil || !d.EarlyCheckout {
		t.Errorf("holiday day = %+v", d)
	}
	if sm := c.Summary; sm.Marked != 4 || sm.Present != 1 || sm.Absent != 1 || sm.Late != 1 || sm.Holiday != 1 || sm.Excused != 0 || sm.HalfDay != 0 {
		t.Errorf("summary = %+v", sm)
	}
	var reports []string
	for _, a := range c.Absences {
		if !strings.HasPrefix(a.Code, "ABS-") {
			t.Errorf("absence code = %q", a.Code)
		}
		reports = append(reports, a.Reason+":"+a.FirstDayAway+".."+a.LastDayAway+":"+a.Stage)
	}
	if got := strings.Join(reports, " "); got != "Fever:2025-05-28..2025-06-02:excused Wedding:2025-06-20..2025-06-21:reported Trip:2025-06-30..2025-07-03:not_excused" {
		t.Fatalf("absences = %s", got)
	}
	// the teacher's note of the kept mark of each day (founder A-35): the later section-A mark on the 4th, null when
	// the teacher left none
	var notes []string
	for _, d := range c.Days {
		n := "<null>"
		if d.Note != nil {
			n = *d.Note
		}
		notes = append(notes, n)
	}
	if got := strings.Join(notes, "|"); got != "note 2025-06-02 B|note 2025-06-03 B|note 2025-06-04 A|<null>" {
		t.Errorf("day notes = %s", got)
	}
	if !strings.Contains(rec.Body.String(), `"note":null`) {
		t.Errorf("a day without a note must carry note null: %s", rec.Body)
	}
	// absence reports still carry neither the office's note nor who reported
	for _, leak := range []string{"reportedBy", "reported_by", "Grandma", "private office", "note 2025-06-04 B"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("calendar carries %q: %s", leak, rec.Body)
		}
	}
	if strings.Count(rec.Body.String(), `"note"`) != len(c.Days) {
		t.Errorf("only days may carry a note: %s", rec.Body)
	}
	if n := s.audits(t, "slf.attendance_calendar.read", "parent1", f.student["asha"]); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}

	// an empty month is a 200 with nothing in it
	rec = s.do(http.MethodGet, alphaHost, calendarPath(f.student["tara"], "2025-06"), parent, "")
	want(t, rec, http.StatusOK, "")
	if !strings.Contains(rec.Body.String(), `"days":[]`) || !strings.Contains(rec.Body.String(), `"absences":[]`) {
		t.Errorf("empty month = %s", rec.Body)
	}

	for _, m := range []string{"2025-13", "2025-6", "2025-00", "0000-01", "June", "2025-06-01", ""} {
		want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], m), parent, ""), http.StatusBadRequest, "")
	}
	want(t, s.do(http.MethodGet, alphaHost, "/me/attendance-calendar?studentId="+f.student["asha"], parent, ""), http.StatusBadRequest, "")

	for _, id := range []string{f.student["meera"], f.student["bina"], "6f1c1d1e-0000-4000-8000-000000000000", "not-a-uuid"} {
		want(t, s.do(http.MethodGet, alphaHost, calendarPath(id, "2025-06"), parent, ""), http.StatusNotFound, "not_found")
	}
	if n := s.audits(t, "slf.attendance_calendar.read", "parent1", f.student["meera"]); n != 0 {
		t.Errorf("a refused read was audited %d times", n)
	}
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), s.signIn(t, alphaHost, "admin", password), ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), s.signIn(t, alphaHost, "plain", password), ""), http.StatusForbidden, "permission_denied")
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE id = $1::uuid`, f.link["sunil-ravi"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["ravi"], "2025-06"), parent, ""), http.StatusNotFound, "not_found")

	// Attendance off: no calendar, the profile still answers
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'att'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), parent, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), parent, ""), http.StatusOK, "")
}

// Founder A-35: self-service is switched per role. A school that takes the calendar permission off the Parent role
// stops the calendar (403, which names no child) and keeps the profile; another family's child is still 404.
func TestASchoolTurnsTheAttendanceCalendarOffForParents(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	parent := s.signIn(t, alphaHost, "parent1", password)
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), parent, ""), http.StatusOK, "")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), parent, ""), http.StatusOK, "")

	// the role edit: slf.*.* becomes the child switcher only (as the roles screen would save it)
	if _, err := s.adm.Exec(bg, `WITH r AS (SELECT id, tenant_id FROM roles WHERE tenant_id = $1 AND code = 'parent'),
		d AS (DELETE FROM role_permissions rp USING r WHERE rp.role_id = r.id AND rp.permission_code = 'slf.*.*')
		INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) SELECT tenant_id, id, 'slf.child_switcher.*', 'own_children' FROM r`,
		s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	before := s.audits(t, "slf.attendance_calendar.read", "parent1", f.student["asha"])
	rec := s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), parent, "")
	want(t, rec, http.StatusForbidden, "permission_denied")
	if strings.Contains(rec.Body.String(), f.student["asha"]) {
		t.Errorf("the 403 names the child: %s", rec.Body)
	}
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["meera"], "2025-06"), parent, ""), http.StatusForbidden, "permission_denied")
	if n := s.audits(t, "slf.attendance_calendar.read", "parent1", f.student["asha"]); n != before {
		t.Errorf("a refused read was audited (%d -> %d)", before, n)
	}
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), parent, ""), http.StatusOK, "")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["meera"]), parent, ""), http.StatusNotFound, "not_found")

	// one parent's override can do the same for the profile
	if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, 'slf.child_switcher.view', 'deny', 'test')`,
		s.tenant["alpha"], s.ids["parent1"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), parent, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["meera"]), s.signIn(t, alphaHost, "parent2", password), ""), http.StatusOK, "")

	// Self-service switched off for the institute: the operations do not exist for it (404)
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'slf'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["meera"]), s.signIn(t, alphaHost, "parent2", password), ""), http.StatusNotFound, "not_found")
}
