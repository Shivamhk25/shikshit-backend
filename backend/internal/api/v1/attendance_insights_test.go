package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestAttendanceInsightsMatchTheMarksAndFollowScope: the figures equal the saved marks for the same filters (counts,
// rate, absentees of the last day, defaulters below the threshold); a teacher limited to one section sees only it; the
// range is checked; only holders of att.attendance_insights.view may read.
func TestAttendanceInsightsMatchTheMarksAndFollowScope(t *testing.T) {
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
	viewer := mkUser("iview", "att.attendance_insights.view")
	capturer := mkUser("icap", "att.capture_attendance.view", "att.capture_attendance.create")
	boss, accountant, nobody := s.signIn(t, "boss").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	ist, _ := time.LoadLocation("Asia/Kolkata")
	today := time.Now().In(ist)
	d := func(n int) string { return today.AddDate(0, 0, n).Format("2006-01-02") }
	year := mk("/academic-years", fmt.Sprintf(`{"code":"Y1","name":"This year","startDate":%q,"endDate":%q}`, d(-300), d(60)))
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	secA, secB := mk("/sections", `{"code":"A","name":"A"}`), mk("/sections", `{"code":"B","name":"B"}`)
	mapA := mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secA))
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secB))
	enrol := func(code, name, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, year, class, sec))
		return kid
	}
	asha, ravi, meera := enrol("R-1", "Asha", secA), enrol("R-2", "Ravi", secA), enrol("R-3", "Meera", secB)
	st := map[string]string{}
	for code, cat := range map[string]string{"P": "present", "A": "absent", "L": "late", "H": "holiday", "HD": "half_day"} {
		st[code] = mk("/attendance-statuses", fmt.Sprintf(`{"code":%q,"name":%q,"category":%q,"color":"#2E7D32"}`, code, code, cat))
	}
	mark := func(sec, date string, marks ...[2]string) {
		t.Helper()
		rows := make([]string, len(marks))
		for i, m := range marks {
			rows[i] = fmt.Sprintf(`{"studentId":%q,"statusId":%q}`, m[0], st[m[1]])
		}
		b := fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q,"date":%q,"rows":[%s]}`, year, class, sec, date, strings.Join(rows, ","))
		if r := s.call("PUT", "/capture-attendance", boss, b); r.Code != http.StatusOK {
			t.Fatalf("mark %s %s = %d %s", sec, date, r.Code, r.Body)
		}
	}
	mark(secA, d(-3), [2]string{asha, "P"}, [2]string{ravi, "A"})
	mark(secB, d(-3), [2]string{meera, "P"})
	mark(secA, d(-2), [2]string{asha, "L"}, [2]string{ravi, "A"})
	mark(secB, d(-2), [2]string{meera, "H"})
	mark(secA, d(-1), [2]string{asha, "HD"}, [2]string{ravi, "P"})
	mark(secB, d(-1), [2]string{meera, "A"})

	type counts struct{ Present, Absent, Late, Excused, HalfDay, Holiday, Total int }
	type person struct {
		StudentID, Name string
		Rate            *float64
	}
	type insights struct {
		Registers             int
		Counts                counts
		Rate                  *float64
		Trend                 []struct{ Date string }
		Absentees, Defaulters []person
	}
	q := func(extra string) string {
		return fmt.Sprintf("/attendance-insights?yearId=%s&from=%s&to=%s%s", year, d(-3), d(-1), extra)
	}
	for name, tok := range map[string]string{"accountant": accountant, "nobody": nobody, "capture only": capturer} {
		if r := s.call("GET", q(""), tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", name, r.Code)
		}
	}
	r := s.call("GET", q(""), viewer, "")
	if r.Code != http.StatusOK {
		t.Fatalf("viewer = %d %s", r.Code, r.Body)
	}
	all := decode[insights](t, r)
	if all.Registers != 6 || all.Counts != (counts{Present: 3, Absent: 3, Late: 1, HalfDay: 1, Holiday: 1, Total: 9}) || len(all.Trend) != 3 {
		t.Errorf("school = %+v", all)
	}
	// (2 x (3 present + 1 late) + 1 half day) / (2 x (9 marks - 1 holiday)) = 56.25%
	if all.Rate == nil || *all.Rate < 56.2 || *all.Rate > 56.3 {
		t.Errorf("rate = %v, want 56.25 rounded", all.Rate)
	}
	// the figures equal the source rows
	var entries int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM attendance_entries WHERE tenant_id = $1`, s.tenantID).Scan(&entries)
	if entries != all.Counts.Total {
		t.Errorf("entries = %d, total = %d", entries, all.Counts.Total)
	}
	if len(all.Absentees) != 1 || all.Absentees[0].StudentID != meera {
		t.Errorf("absentees on the last day = %+v, want Meera", all.Absentees)
	}
	if len(all.Defaulters) != 2 || all.Defaulters[0].StudentID != ravi || all.Defaulters[1].StudentID != meera {
		t.Errorf("defaulters = %+v, want Ravi (33.3) then Meera (50)", all.Defaulters)
	}
	if one := decode[insights](t, s.call("GET", q("&threshold=40"), boss, "")); len(one.Defaulters) != 1 {
		t.Errorf("threshold 40 = %+v", one.Defaulters)
	}
	if sec := decode[insights](t, s.call("GET", q("&sectionId="+secB), boss, "")); sec.Counts.Total != 3 || sec.Registers != 3 {
		t.Errorf("section B = %+v", sec)
	}

	// a teacher whose insights grant covers section A only
	var rid, uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'iteach', 'iteach') RETURNING id::text`, s.tenantID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, 'att.attendance_insights.view', 'class_section')`, s.tenantID, rid); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'iteach', 'iteach', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, uid, mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	teacher := s.signIn(t, "iteach").AccessToken
	own := decode[insights](t, s.call("GET", q(""), teacher, ""))
	if own.Counts != (counts{Present: 2, Absent: 2, Late: 1, HalfDay: 1, Total: 6}) || len(own.Absentees) != 0 || len(own.Defaulters) != 1 || own.Defaulters[0].StudentID != ravi {
		t.Errorf("teacher sees = %+v, want section A only", own)
	}
	if other := decode[insights](t, s.call("GET", q("&sectionId="+secB), teacher, "")); other.Counts.Total != 0 {
		t.Errorf("teacher asking for section B = %+v, want nothing", other.Counts)
	}

	for name, path := range map[string]string{
		"to before from":    fmt.Sprintf("/attendance-insights?yearId=%s&from=%s&to=%s", year, d(-1), d(-3)),
		"more than 92 days": fmt.Sprintf("/attendance-insights?yearId=%s&from=%s&to=%s", year, d(-100), d(-1)),
		"outside the year":  fmt.Sprintf("/attendance-insights?yearId=%s&from=%s&to=%s", year, d(-320), d(-300)),
		"bad threshold":     q("&threshold=0"),
	} {
		if r := s.call("GET", path, boss, ""); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
}
