package apiv1_test

import (
	"net/http"
	"testing"
	"time"
)

type todayOut struct {
	Date    string
	Student struct {
		ID, Name  string
		ClassName *string
	}
	Attendance *struct {
		Status, Label, Tone string
		Note                *string
	}
	Fees *struct {
		Currency     string
		OverdueTotal int
		NextDue      *struct {
			ScheduleName, DueOn string
			Amount              int
		}
	}
	Notices *struct {
		Unread int
		Latest []struct{ ID, Title string }
	}
	Events *[]struct{ Date, Title, Kind string }
}

// todayFixture is receiptsFixture (parent of Asha, student account of Ravi) with, on 2026-04-08, Asha marked present
// with a note, a holiday on the 14th, events on the 20th and the 30th (outside the 14 days), an inactive event and
// a deleted holiday, and four notifications for the parent, one read. The clock of the Today service is pinned.
type todayFixture struct {
	receiptsFixture
	clock time.Time
}

func newTodayFixture(t *testing.T) *todayFixture {
	t.Helper()
	f := &todayFixture{receiptsFixture: newReceiptsFixture(t), clock: time.Date(2026, 4, 8, 4, 0, 0, 0, time.UTC)} // 09:30 in India
	s := f.s
	s.today.Now = func() time.Time { return f.clock }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.adm.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO attendance_statuses (tenant_id, code, name, short_name, category, color) VALUES ($1, 'P1', 'Present', 'P', 'present', '#2E7D32')`, s.tenantID)
	exec(`INSERT INTO attendance_registers (tenant_id, year_id, class_id, section_id, attendance_date)
		SELECT tenant_id, year_id, class_id, section_id, DATE '2026-04-08' FROM student_enrollments WHERE student_id = $1::uuid`, f.asha)
	exec(`INSERT INTO attendance_entries (tenant_id, register_id, student_id, status_id, note)
		SELECT r.tenant_id, r.id, $1::uuid, (SELECT id FROM attendance_statuses WHERE code = 'P1'), 'Good morning'
		FROM attendance_registers r WHERE r.attendance_date = DATE '2026-04-08'`, f.asha)
	exec(`INSERT INTO holidays (tenant_id, year_id, title, holiday_type, start_date, end_date, deleted_at) VALUES
		($1, $2::uuid, 'Ambedkar Jayanti', 'public', DATE '2026-04-14', DATE '2026-04-14', NULL),
		($1, $2::uuid, 'Removed holiday', 'school', DATE '2026-04-09', DATE '2026-04-09', now())`, s.tenantID, f.year)
	exec(`INSERT INTO calendar_events (tenant_id, year_id, title, event_type, start_date, end_date, status) VALUES
		($1, $2::uuid, 'Sports day', 'event', DATE '2026-04-20', DATE '2026-04-20', 'active'),
		($1, $2::uuid, 'Too far', 'event', DATE '2026-04-30', DATE '2026-04-30', 'active'),
		($1, $2::uuid, 'Cancelled', 'event', DATE '2026-04-10', DATE '2026-04-10', 'inactive')`, s.tenantID, f.year)
	for i, title := range []string{"Old read", "First", "Second", "Third"} {
		exec(`INSERT INTO notifications (tenant_id, user_id, kind, title, body, created_at, read_at)
			VALUES ($1, $2::uuid, 'test', $3::text, '', now() - make_interval(mins => 10 - $4::int), CASE WHEN $4::int = 0 THEN now() END)`, s.tenantID, f.parentID, title, i)
	}
	return f
}

func (f *todayFixture) get(t *testing.T, token, query string) todayOut {
	t.Helper()
	r := f.s.call("GET", "/me/today"+query, token, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET /me/today%s = %d %s", query, r.Code, r.Body)
	}
	return decode[todayOut](t, r)
}

func (f *todayFixture) audits(t *testing.T, user string) int {
	t.Helper()
	var n int
	if err := f.s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'slf.today_view.read' AND actor_id = $1::uuid`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// SLF-02: the parent's Today view of their child, every card filled; another family's child is 404; the cards come
// from a 60-second cache but the child rule and the audit run on every request.
func TestMyToday(t *testing.T) {
	f := newTodayFixture(t)
	s := f.s
	v := f.get(t, f.parent, "?studentId="+f.asha)
	if v.Date != "2026-04-08" || v.Student.ID != f.asha || v.Student.Name != "Asha" || v.Student.ClassName == nil || *v.Student.ClassName != "Class 5 A" {
		t.Errorf("date/student = %s %+v", v.Date, v.Student)
	}
	if a := v.Attendance; a == nil || a.Status != "present" || a.Label != "Present" || a.Tone != "success" || a.Note == nil || *a.Note != "Good morning" {
		t.Errorf("attendance = %+v", a)
	}
	// Term 1 (₹2,500, ₹1,000 paid at the counter) is due on the 10th
	if fe := v.Fees; fe == nil || fe.Currency != "INR" || fe.OverdueTotal != 0 || fe.NextDue == nil || fe.NextDue.ScheduleName != "Term 1" ||
		fe.NextDue.DueOn != "2026-04-10" || fe.NextDue.Amount != 150000 {
		t.Errorf("fees = %+v", fe)
	}
	if n := v.Notices; n == nil || n.Unread != 3 || len(n.Latest) != 3 || n.Latest[0].Title != "Third" || n.Latest[2].Title != "First" {
		t.Errorf("notices = %+v", n)
	}
	if e := v.Events; e == nil || len(*e) != 2 || (*e)[0].Title != "Ambedkar Jayanti" || (*e)[0].Kind != "holiday" || (*e)[0].Date != "2026-04-14" ||
		(*e)[1].Title != "Sports day" || (*e)[1].Kind != "event" {
		t.Errorf("events = %+v", e)
	}

	// cached: a new notification is not seen for 60 seconds, then it is
	if _, err := s.adm.Exec(bg, `INSERT INTO notifications (tenant_id, user_id, kind, title, body) VALUES ($1, $2::uuid, 'test', 'Fourth', '')`, s.tenantID, f.parentID); err != nil {
		t.Fatal(err)
	}
	if v := f.get(t, f.parent, "?studentId="+f.asha); v.Notices.Unread != 3 {
		t.Errorf("within 60 s unread = %d, want the cached 3", v.Notices.Unread)
	}
	f.clock = f.clock.Add(61 * time.Second)
	if v := f.get(t, f.parent, "?studentId="+f.asha); v.Notices.Unread != 4 || v.Notices.Latest[0].Title != "Fourth" {
		t.Errorf("after 61 s notices = %+v, want 4 unread", v.Notices)
	}
	if n := f.audits(t, f.parentID); n != 3 {
		t.Errorf("audited reads = %d, want 3 (one per request, cached or not)", n)
	}

	// a cached view does not outlive the child rule: "no access" is 404 at once
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE student_id = $1::uuid`, f.asha); err != nil {
		t.Fatal(err)
	}
	r := s.call("GET", "/me/today?studentId="+f.asha, f.parent, "")
	wantCode(t, "no-access child, cached", r, r.Body.String(), http.StatusNotFound, "not_found")
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = false WHERE student_id = $1::uuid`, f.asha); err != nil {
		t.Fatal(err)
	}

	// another family's child, an unknown or malformed id: 404; a parent must say which child
	for _, q := range []string{"?studentId=" + f.ravi, "?studentId=00000000-0000-4000-8000-000000000001", "?studentId=nope"} {
		r := s.call("GET", "/me/today"+q, f.parent, "")
		wantCode(t, "parent GET /me/today"+q, r, r.Body.String(), http.StatusNotFound, "not_found")
	}
	r = s.call("GET", "/me/today", f.parent, "")
	wantCode(t, "parent without studentId", r, r.Body.String(), http.StatusBadRequest, "validation_failed")

	// a holiday with no mark reads as holiday; after the due date the schedule is overdue
	f.clock = time.Date(2026, 4, 14, 4, 0, 0, 0, time.UTC)
	v = f.get(t, f.parent, "?studentId="+f.asha)
	if a := v.Attendance; a == nil || a.Status != "holiday" || a.Label != "Ambedkar Jayanti" {
		t.Errorf("holiday attendance = %+v", a)
	}
	if fe := v.Fees; fe == nil || fe.OverdueTotal != 150000 || fe.NextDue != nil {
		t.Errorf("fees after the due date = %+v", fe)
	}
	// a school day with no mark is not_marked
	f.clock = time.Date(2026, 4, 15, 4, 0, 0, 0, time.UTC)
	if a := f.get(t, f.parent, "?studentId="+f.asha).Attendance; a == nil || a.Status != "not_marked" {
		t.Errorf("unmarked attendance = %+v", a)
	}

	// a student account: its own view without studentId; no fees card (fees are a parent's screen); not Asha's
	v = f.get(t, f.raviToken, "")
	if v.Student.ID != f.ravi || v.Fees != nil || v.Attendance == nil || v.Events == nil || v.Notices == nil {
		t.Errorf("student's own view = %+v", v)
	}
	r = s.call("GET", "/me/today?studentId="+f.asha, f.raviToken, "")
	wantCode(t, "student, another student", r, r.Body.String(), http.StatusNotFound, "not_found")
}

// SLF-02: slf.today_view.view is needed (403); a card whose permission the caller lacks, or whose module is off, is
// null; with Self-service off the view does not exist (404).
func TestMyTodayCardsFollowAccess(t *testing.T) {
	f := newTodayFixture(t)
	s := f.s
	q := "?studentId=" + f.asha
	deny := func(code string) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, $3, 'deny', 'test')`,
			s.tenantID, f.parentID, code); err != nil {
			t.Fatal(err)
		}
	}
	module := func(code string, on bool) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = $2 WHERE tenant_id = $1 AND module_code = $3`, s.tenantID, on, code); err != nil {
			t.Fatal(err)
		}
	}
	for _, who := range []string{f.tina, f.acct} {
		r := s.call("GET", "/me/today"+q, who, "")
		wantCode(t, "staff GET /me/today", r, r.Body.String(), http.StatusForbidden, "permission_denied")
	}

	deny("slf.attendance_calendar.view")
	v := f.get(t, f.parent, q)
	if v.Attendance != nil || v.Fees == nil || v.Notices == nil || v.Events == nil {
		t.Errorf("without the calendar permission = %+v, want only attendance null", v)
	}
	deny("slf.fee_dues.view")
	if v := f.get(t, f.parent, q); v.Attendance != nil || v.Fees != nil || v.Notices == nil {
		t.Errorf("without the fee permission = %+v, want fees null", v)
	}
	if _, err := s.adm.Exec(bg, `DELETE FROM user_permission_overrides WHERE user_id = $1::uuid`, f.parentID); err != nil {
		t.Fatal(err)
	}

	module("att", false)
	if v := f.get(t, f.parent, q); v.Attendance != nil || v.Fees == nil {
		t.Errorf("Attendance off = %+v, want attendance null", v)
	}
	module("att", true)
	module("fee", false)
	if v := f.get(t, f.parent, q); v.Fees != nil || v.Attendance == nil {
		t.Errorf("Fees off = %+v, want fees null", v)
	}
	module("fee", true)
	module("aca", false)
	if v := f.get(t, f.parent, q); v.Events != nil || v.Attendance == nil || v.Attendance.Status != "present" {
		t.Errorf("Academic off = %+v, want events null", v)
	}
	module("aca", true)

	module("slf", false)
	r := s.call("GET", "/me/today"+q, f.parent, "")
	wantCode(t, "Self-service off", r, r.Body.String(), http.StatusNotFound, "not_found")
	module("slf", true)

	deny("slf.today_view.view")
	r = s.call("GET", "/me/today"+q, f.parent, "")
	wantCode(t, "without slf.today_view.view", r, r.Body.String(), http.StatusForbidden, "permission_denied")
}
