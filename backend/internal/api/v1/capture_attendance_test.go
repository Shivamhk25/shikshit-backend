package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestCaptureAttendanceFollowsPermissionsScopeAndRules: a role with only `view` reads the roster but cannot save; a role
// with `create` saves; the Accountant and a user with no role are refused. The roster shows the default status for an
// unmarked student; a save creates the day's register once, is all-or-nothing, and saving the same marks again changes
// nothing. A teacher limited to one class section cannot reach another.
func TestCaptureAttendanceFollowsPermissionsScopeAndRules(t *testing.T) {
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
	viewer := mkUser("cview", "att.capture_attendance.view")
	boss, accountant, nobody := s.signIn(t, "boss").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	var teacher string

	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	// dates are relative to today in India: a day before today is locked under the default cut-off (23:59 the same day)
	ist, _ := time.LoadLocation("Asia/Kolkata")
	today := time.Now().In(ist)
	d := func(n int) string { return today.AddDate(0, 0, n).Format("2006-01-02") }
	year := mk("/academic-years", fmt.Sprintf(`{"code":"Y1","name":"This year","startDate":%q,"endDate":%q}`, d(-300), d(60)))
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	secA := mk("/sections", `{"code":"A","name":"Section A"}`)
	secB := mk("/sections", `{"code":"B","name":"Section B"}`)
	mapA := mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secA))
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secB))
	enrol := func(code, name, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, year, class, sec))
		return kid
	}
	asha, ravi, other := enrol("R-1", "Asha", secA), enrol("R-2", "Ravi", secA), enrol("R-3", "Meera", secB)
	// Ravi's mother has a parent account; Asha's father has one too but must not see her (no access)
	parent := func(name, kid string, noAccess bool) string {
		g := mk("/guardians", fmt.Sprintf(`{"name":%q,"phone":"9876543210"}`, name))
		link := mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, kid, g))
		if noAccess {
			if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE id = $1`, link); err != nil {
				t.Fatal(err)
			}
		}
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id) VALUES ($1, $2::text, $2::text, 'active', $3, 'guardian', $4) RETURNING id::text`,
			s.tenantID, name, hash, g).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	raviMum := parent("ravimum", ravi, false)
	ashaDad := parent("ashadad", asha, true)
	ashaMum := parent("ashamum", asha, false)
	told := func(uid string) int {
		var n int
		_ = s.adm.QueryRow(bg, `SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'attendance.absent'`, uid).Scan(&n)
		return n
	}
	present := mk("/attendance-statuses", `{"code":"P","name":"Present","category":"present","color":"#2E7D32","isDefault":true}`)
	absent := mk("/attendance-statuses", `{"code":"A","name":"Absent","category":"absent","color":"#C62828"}`)
	off := mk("/attendance-statuses", `{"code":"X","name":"Retired","category":"late","color":"#999999"}`)
	if r := s.call("PUT", "/attendance-statuses/"+off, boss, `{"code":"X","name":"Retired","category":"late","color":"#999999","status":"inactive"}`); r.Code != http.StatusOK {
		t.Fatalf("deactivate = %d %s", r.Code, r.Body)
	}

	q := func(sec, date string) string {
		return fmt.Sprintf("/capture-attendance?yearId=%s&classId=%s&sectionId=%s&date=%s", year, class, sec, date)
	}
	save := func(sec, date string, rows ...string) string {
		return fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q,"date":%q,"rows":[%s]}`, year, class, sec, date, strings.Join(rows, ","))
	}
	row := func(student, status string, extra string) string {
		return fmt.Sprintf(`{"studentId":%q,"statusId":%q%s}`, student, status, extra)
	}
	good := save(secA, d(-10), row(asha, present, ""), row(ravi, absent, `,"note":"Fever"`))

	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody} {
		if r := s.call("GET", q(secA, d(-10)), tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s GET = %d, want 403", name, r.Code)
		}
		if r := s.call("PUT", "/capture-attendance", tok, good); r.Code != http.StatusForbidden {
			t.Errorf("%s PUT = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("GET", q(secA, d(-10)), "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	if r := s.call("PUT", "/capture-attendance", viewer, good); r.Code != http.StatusForbidden {
		t.Errorf("viewer PUT = %d, want 403", r.Code)
	}

	type sheet struct {
		Register *struct{ Code string }
		Statuses []struct{ ID string }
		Students []struct {
			StudentID, Name, StatusID string
			Marked                    bool
			Note                      *string
		}
	}
	r := s.call("GET", q(secA, d(-10)), viewer, "")
	if r.Code != http.StatusOK {
		t.Fatalf("viewer GET = %d %s", r.Code, r.Body)
	}
	before := decode[sheet](t, r)
	if before.Register != nil || len(before.Students) != 2 || len(before.Statuses) != 2 {
		t.Fatalf("before = %+v", before)
	}
	for _, st := range before.Students {
		if st.StatusID != present || st.Marked {
			t.Errorf("an unmarked student shows the default status: %+v", st)
		}
	}

	r = s.call("PUT", "/capture-attendance", boss, good)
	if r.Code != http.StatusOK {
		t.Fatalf("save = %d %s", r.Code, r.Body)
	}
	res := decode[struct {
		RegisterCode                          string
		Created, Updated, Unchanged, Notified int
	}](t, r)
	if res.RegisterCode != "ATR-000001" || res.Created != 2 || res.Updated != 0 || res.Unchanged != 0 || res.Notified != 1 {
		t.Errorf("first save = %+v", res)
	}
	if told(raviMum) != 1 || told(ashaMum) != 0 {
		t.Errorf("told: Ravi's mother %d (want 1), Asha's mother %d (want 0, Asha is present)", told(raviMum), told(ashaMum))
	}
	res = decode[struct {
		RegisterCode                          string
		Created, Updated, Unchanged, Notified int
	}](t, s.call("PUT", "/capture-attendance", boss, good))
	if res.RegisterCode != "ATR-000001" || res.Created != 0 || res.Updated != 0 || res.Unchanged != 2 || res.Notified != 0 || told(raviMum) != 1 {
		t.Errorf("same save again = %+v, told %d", res, told(raviMum))
	}
	after := decode[sheet](t, s.call("GET", q(secA, d(-10)), boss, ""))
	if after.Register == nil || after.Register.Code != "ATR-000001" {
		t.Fatalf("after = %+v", after)
	}
	for _, st := range after.Students {
		if st.StudentID == ravi && (st.StatusID != absent || !st.Marked || st.Note == nil || *st.Note != "Fever") {
			t.Errorf("ravi = %+v", st)
		}
	}
	// changing one mark updates one row
	res = decode[struct {
		RegisterCode                          string
		Created, Updated, Unchanged, Notified int
	}](t, s.call("PUT", "/capture-attendance", boss, save(secA, d(-10), row(asha, absent, `,"earlyCheckout":true`), row(ravi, absent, `,"note":"Fever"`))))
	if res.Updated != 1 || res.Unchanged != 1 || res.Created != 0 || res.Notified != 1 || told(ashaMum) != 1 || told(ashaDad) != 0 {
		t.Errorf("one change = %+v; a guardian without access must not be told (told %d)", res, told(ashaDad))
	}

	for name, b := range map[string]string{
		"student of another section": save(secA, d(-9), row(asha, present, ""), row(other, present, "")),
		"unknown status":             save(secA, d(-9), row(asha, "00000000-0000-4000-8000-000000000000", "")),
		"inactive status":            save(secA, d(-9), row(asha, off, "")),
		"same student twice":         save(secA, d(-9), row(asha, present, ""), row(asha, absent, "")),
		"date outside the year":      save(secA, d(-400), row(asha, present, "")),
		"bad date":                   save(secA, "02/07/2026", row(asha, present, "")),
	} {
		if r := s.call("PUT", "/capture-attendance", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	// a refused save writes nothing: no register for that day, and the good row before the bad one was not kept
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM attendance_registers WHERE attendance_date = '2026-07-02'`).Scan(&n)
	if n != 0 {
		t.Errorf("registers for the refused day = %d, want 0", n)
	}
	if r := s.call("GET", q(secA, d(-400)), boss, ""); r.Code != http.StatusBadRequest {
		t.Errorf("roster outside the year = %d", r.Code)
	}

	// a teacher whose grant is limited to class sections, assigned to section A only
	var rid, uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'cteach', 'cteach') RETURNING id::text`, s.tenantID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"att.capture_attendance.view", "att.capture_attendance.create", "att.capture_attendance.edit"} {
		if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, $3, 'class_section')`, s.tenantID, rid, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'cteach', 'cteach', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
		t.Fatal(err)
	}
	teacher = s.signIn(t, "cteach").AccessToken
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, uid, mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", q(secA, d(-10)), teacher, ""); r.Code != http.StatusOK {
		t.Errorf("teacher own section = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", q(secB, d(-10)), teacher, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher other section GET = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/capture-attendance", teacher, save(secB, d(-10), row(other, present, ""))); r.Code != http.StatusNotFound {
		t.Errorf("teacher other section PUT = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/capture-attendance", teacher, save(secA, d(0), row(asha, present, ""))); r.Code != http.StatusOK {
		t.Errorf("teacher own section PUT = %d %s", r.Code, r.Body)
	}
	// the lock: past days are locked; a teacher (class-section grant, even with edit) cannot change them, the Admin can
	type lockView struct{ Locked, Editable bool }
	if lv := decode[lockView](t, s.call("GET", q(secA, d(-10)), teacher, "")); !lv.Locked || lv.Editable {
		t.Errorf("teacher past day = %+v, want locked and not editable", lv)
	}
	if lv := decode[lockView](t, s.call("GET", q(secA, d(0)), teacher, "")); lv.Locked || !lv.Editable {
		t.Errorf("teacher today = %+v, want open and editable", lv)
	}
	if lv := decode[lockView](t, s.call("GET", q(secA, d(-10)), boss, "")); !lv.Locked || !lv.Editable {
		t.Errorf("admin past day = %+v, want locked but editable", lv)
	}
	if lv := decode[lockView](t, s.call("GET", q(secA, d(0)), viewer, "")); lv.Editable {
		t.Errorf("viewer = %+v, want not editable", lv)
	}
	past := save(secA, d(-5), row(asha, present, ""))
	if r := s.call("PUT", "/capture-attendance", teacher, past); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), `"locked"`) {
		t.Errorf("teacher locked day = %d %s, want 409 locked", r.Code, r.Body)
	}

	// the settings: anyone who captures can read them; only a school-wide editor changes them
	if r := s.call("GET", "/attendance-settings", viewer, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"cutoffTime":"23:59"`) || !strings.Contains(r.Body.String(), `"lockAfterDays":0`) {
		t.Errorf("default settings = %d %s", r.Code, r.Body)
	}
	wide := `{"cutoffTime":"11:00","lockAfterDays":30}`
	if r := s.call("PUT", "/attendance-settings", viewer, wide); r.Code != http.StatusForbidden {
		t.Errorf("viewer settings = %d, want 403", r.Code)
	}
	if r := s.call("PUT", "/attendance-settings", teacher, wide); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "school_wide_only") {
		t.Errorf("teacher settings = %d %s, want 403 school_wide_only", r.Code, r.Body)
	}
	for _, b := range []string{`{"cutoffTime":"25:00","lockAfterDays":0}`, `{"cutoffTime":"11:00","lockAfterDays":61}`} {
		if r := s.call("PUT", "/attendance-settings", boss, b); r.Code != http.StatusBadRequest {
			t.Errorf("bad settings %s = %d", b, r.Code)
		}
	}
	if r := s.call("PUT", "/attendance-settings", boss, wide); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"cutoffTime":"11:00"`) {
		t.Errorf("admin settings = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/capture-attendance", teacher, past); r.Code != http.StatusOK {
		t.Errorf("teacher after 30 days' grace = %d %s", r.Code, r.Body)
	}
	var reads, saves int

	_ = s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action = 'capture_attendance.view'), count(*) FILTER (WHERE action = 'capture_attendance.save') FROM audit_log`).Scan(&reads, &saves)
	if reads < 3 || saves < 4 {
		t.Errorf("audit: reads = %d (want at least 3), saves = %d (want at least 4)", reads, saves)
	}
}
