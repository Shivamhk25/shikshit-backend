package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

type workspaceOut struct {
	Date     string
	Sections *[]struct {
		ClassSectionID   string `json:"classSectionId"`
		Name             string
		Students         int
		AttendanceMarked bool
	}
	ApprovalsWaiting *int
	AbsenceReports   *struct{ ThisWeek int }
	Notices          *struct {
		Unread int
		Latest []struct{ Title string }
	}
}

// workspaceFixture is feeOnlineFixture (Class 5 A with Asha and Ravi) plus Class 6 B with Meera, on Wednesday
// 2026-04-08. Tina (Teacher) is assigned Class 5 A only, and Class 5 A's attendance is marked today. Absence reports:
// Asha this week, Ravi last week, a deleted one for Ravi this week, Meera (not Tina's) this week. Approval requests
// are listed below; Tina may decide one of them. Tina has two notifications (one read).
type workspaceFixture struct {
	feeOnlineFixture
	tinaID, sec5A, sec6B string
}

func newWorkspaceFixture(t *testing.T) workspaceFixture {
	t.Helper()
	f := workspaceFixture{feeOnlineFixture: newFeeOnlineFixture(t)}
	s := f.s
	s.workspace.Now = func() time.Time { return time.Date(2026, 4, 8, 4, 0, 0, 0, time.UTC) }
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
	f.tinaID = one(`SELECT id::text FROM users WHERE username = 'tina'`)
	f.sec5A = one(`SELECT id::text FROM class_section_mappings WHERE class_id = $1::uuid`, f.class)
	c6 := one(`INSERT INTO classes (tenant_id, code, name, display_order) VALUES ($1, 'VI', 'Class 6', 6) RETURNING id::text`, s.tenantID)
	b := one(`INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'B', 'B') RETURNING id::text`, s.tenantID)
	f.sec6B = one(`INSERT INTO class_section_mappings (tenant_id, year_id, class_id, section_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, s.tenantID, f.year, c6, b)
	meera := one(`INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth) VALUES ($1, '3', 'Meera', 'female', DATE '2015-01-01') RETURNING id::text`, s.tenantID)
	exec(`INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid)`, s.tenantID, meera, f.year, c6, b)
	exec(`INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref) VALUES ($1, $2::uuid, 'class_section', $3)`, s.tenantID, f.tinaID, f.sec5A)
	// an assignment that has ended does not count
	exec(`INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref, starts_at, ends_at) VALUES ($1, $2::uuid, 'class_section', $3, now() - interval '30 days', now() - interval '1 day')`, s.tenantID, f.tinaID, f.sec6B)
	exec(`INSERT INTO attendance_statuses (tenant_id, code, name, category, color) VALUES ($1, 'P1', 'Present', 'present', '#2E7D32')`, s.tenantID)
	reg := one(`INSERT INTO attendance_registers (tenant_id, year_id, class_id, section_id, attendance_date) SELECT tenant_id, year_id, class_id, section_id, DATE '2026-04-08'
		FROM class_section_mappings WHERE id = $1::uuid RETURNING id::text`, f.sec5A)
	exec(`INSERT INTO attendance_entries (tenant_id, register_id, student_id, status_id) VALUES ($1, $2::uuid, $3::uuid, (SELECT id FROM attendance_statuses WHERE code = 'P1'))`, s.tenantID, reg, f.asha)
	// Class 6 B has a register for today with no mark yet
	exec(`INSERT INTO attendance_registers (tenant_id, year_id, class_id, section_id, attendance_date) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, DATE '2026-04-08')`, s.tenantID, f.year, c6, b)
	absence := func(student, first, last string, deleted bool) {
		exec(`INSERT INTO student_absence_reports (tenant_id, student_id, reason, first_day_away, last_day_away, deleted_at) VALUES ($1, $2::uuid, 'Fever', $3::date, $4::date, CASE WHEN $5 THEN now() END)`,
			s.tenantID, student, first, last, deleted)
	}
	absence(f.asha, "2026-04-06", "2026-04-07", false)
	absence(f.ravi, "2026-04-01", "2026-04-02", false)
	absence(f.ravi, "2026-04-09", "2026-04-09", true)
	absence(meera, "2026-04-08", "2026-04-08", false)
	// approval requests, one step each: requester, status, the step's permission and the scope (empty = none)
	for i, r := range []struct{ by, status, perm, scope string }{
		{"boss", "pending", "att.attendance_registers.edit", f.sec5A},  // Tina may decide: counts
		{"boss", "approved", "att.attendance_registers.edit", f.sec5A}, // decided: does not count
		{"tina", "pending", "att.attendance_registers.edit", f.sec5A},  // her own: does not count
		{"boss", "pending", "att.attendance_registers.edit", f.sec6B},  // outside her live sections: does not count
		{"boss", "pending", "fee.fee_types.edit", ""},                  // only the Accountant may decide: counts once delegated
	} {
		exec(`WITH r AS (INSERT INTO approval_requests (tenant_id, type_key, subject_id, requester_id, status, current_step, step_count, decided_at, scope_type, scope_ref)
				SELECT $1, 'test.thing', $2::text, u.id, $4::text, 1, 1, CASE WHEN $4::text = 'pending' THEN NULL ELSE now() END,
					CASE WHEN $6 <> '' THEN 'class_section' END, NULLIF($6, '')
				FROM users u WHERE u.username = $3 RETURNING tenant_id, id)
			INSERT INTO approval_steps (tenant_id, request_id, step_no, name, permission) SELECT tenant_id, id, 1, 'Check', $5 FROM r`,
			s.tenantID, fmt.Sprint("s", i), r.by, r.status, r.perm, r.scope)
	}
	exec(`INSERT INTO notifications (tenant_id, user_id, kind, title, body, read_at) VALUES ($1, $2::uuid, 'test', 'Read one', '', now()), ($1, $2::uuid, 'test', 'Staff meeting', '', NULL)`, s.tenantID, f.tinaID)
	return f
}

func (f workspaceFixture) get(t *testing.T, token string) workspaceOut {
	t.Helper()
	r := f.s.call("GET", "/me/workspace", token, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET /me/workspace = %d %s", r.Code, r.Body)
	}
	return decode[workspaceOut](t, r)
}

// STF-01: a teacher's workspace shows their own live class section only, with its students and today's attendance
// state, this week's absence reports of their students, the requests waiting for their decision (as the /approvals inbox counts) and notices.
func TestMyWorkspace(t *testing.T) {
	f := newWorkspaceFixture(t)
	v := f.get(t, f.tina)
	if v.Date != "2026-04-08" {
		t.Errorf("date = %s", v.Date)
	}
	if v.Sections == nil || len(*v.Sections) != 1 {
		t.Fatalf("sections = %+v, want only Class 5 A", v.Sections)
	}
	if x := (*v.Sections)[0]; x.ClassSectionID != f.sec5A || x.Name != "Class 5 A" || x.Students != 2 || !x.AttendanceMarked {
		t.Errorf("section = %+v", x)
	}
	if v.AbsenceReports == nil || v.AbsenceReports.ThisWeek != 1 {
		t.Errorf("absence reports = %+v, want 1 (Asha this week)", v.AbsenceReports)
	}
	inbox := func() int {
		t.Helper()
		r := f.s.call("GET", "/approvals", f.tina, "")
		if r.Code != http.StatusOK {
			t.Fatalf("GET /approvals = %d %s", r.Code, r.Body)
		}
		return decode[struct{ Page struct{ Total int } }](t, r).Page.Total
	}
	count := func(p *int) any {
		if p == nil {
			return nil
		}
		return *p
	}
	// someone else's request in Class 5 A counts; her own, a decided one, one in Class 6 B and the Accountant's do not
	if n := inbox(); v.ApprovalsWaiting == nil || *v.ApprovalsWaiting != 1 || n != 1 {
		t.Errorf("approvals waiting = %v, /approvals inbox = %d, want 1", count(v.ApprovalsWaiting), n)
	}
	// while the Accountant has handed their approvals to Tina, the fee request counts too
	if _, err := f.s.adm.Exec(bg, `INSERT INTO approval_delegations (tenant_id, delegator_id, delegate_id, starts_at, ends_at)
		SELECT $1, id, $2::uuid, now() - interval '1 hour', now() + interval '1 day' FROM users WHERE username = 'acct'`, f.s.tenantID, f.tinaID); err != nil {
		t.Fatal(err)
	}
	if v, n := f.get(t, f.tina), inbox(); v.ApprovalsWaiting == nil || *v.ApprovalsWaiting != 2 || n != 2 {
		t.Errorf("with the delegation: approvals waiting = %v, /approvals inbox = %d, want 2", count(v.ApprovalsWaiting), n)
	}
	if v.Notices == nil || v.Notices.Unread != 1 || len(v.Notices.Latest) != 2 {
		t.Errorf("notices = %+v", v.Notices)
	}

	// once the assignment to Class 6 B is live again, its unmarked register and Meera's report count too
	if _, err := f.s.adm.Exec(bg, `UPDATE scope_assignments SET ends_at = NULL WHERE scope_ref = $1`, f.sec6B); err != nil {
		t.Fatal(err)
	}
	v = f.get(t, f.tina)
	if v.Sections == nil || len(*v.Sections) != 2 || (*v.Sections)[1].Name != "Class 6 B" || (*v.Sections)[1].AttendanceMarked || (*v.Sections)[1].Students != 1 ||
		v.AbsenceReports.ThisWeek != 2 {
		t.Errorf("with Class 6 B = %+v / %+v", v.Sections, v.AbsenceReports)
	}

	// a tenant-wide attendance grant does not make every section the Principal's own
	if v := f.get(t, f.pria); v.Sections == nil || len(*v.Sections) != 0 || v.AbsenceReports == nil || v.AbsenceReports.ThisWeek != 0 {
		t.Errorf("principal = %+v / %+v, want no own sections", v.Sections, v.AbsenceReports)
	}
}

// STF-01: stf.my_workspace.view is needed (403, so a parent is refused); a card whose permission the caller lacks or
// whose module is off is null; with the Staff module off the workspace does not exist (404).
func TestMyWorkspaceCardsFollowAccess(t *testing.T) {
	f := newWorkspaceFixture(t)
	s := f.s
	r := s.call("GET", "/me/workspace", f.parent, "")
	wantCode(t, "parent GET /me/workspace", r, r.Body.String(), http.StatusForbidden, "permission_denied")

	// the Accountant holds stf.*.* but no attendance permission
	if v := f.get(t, f.acct); v.Sections != nil || v.AbsenceReports != nil || v.ApprovalsWaiting == nil || v.Notices == nil {
		t.Errorf("accountant = %+v", v)
	}
	deny := func(code string) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, $3, 'deny', 'test')`,
			s.tenantID, f.tinaID, code); err != nil {
			t.Fatal(err)
		}
	}
	module := func(code string, on bool) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = $2 WHERE tenant_id = $1 AND module_code = $3`, s.tenantID, on, code); err != nil {
			t.Fatal(err)
		}
	}
	deny("att.student_absences.view")
	if v := f.get(t, f.tina); v.AbsenceReports != nil || v.Sections == nil || len(*v.Sections) != 1 {
		t.Errorf("without the absences permission = %+v", v)
	}
	deny("att.capture_attendance.view")
	if v := f.get(t, f.tina); v.AbsenceReports != nil || v.Sections != nil || v.ApprovalsWaiting == nil {
		t.Errorf("without the capture permission = %+v", v)
	}
	if _, err := s.adm.Exec(bg, `DELETE FROM user_permission_overrides WHERE user_id = $1::uuid`, f.tinaID); err != nil {
		t.Fatal(err)
	}
	module("att", false)
	if v := f.get(t, f.tina); v.Sections != nil || v.AbsenceReports != nil || v.ApprovalsWaiting == nil {
		t.Errorf("Attendance off = %+v", v)
	}
	module("att", true)
	module("wfl", false)
	if v := f.get(t, f.tina); v.ApprovalsWaiting != nil || v.Sections == nil {
		t.Errorf("Workflow off = %+v", v)
	}
	module("wfl", true)
	module("stf", false)
	r = s.call("GET", "/me/workspace", f.tina, "")
	wantCode(t, "Staff off", r, r.Body.String(), http.StatusNotFound, "not_found")
	module("stf", true)
	deny("stf.my_workspace.view")
	r = s.call("GET", "/me/workspace", f.tina, "")
	wantCode(t, "without stf.my_workspace.view", r, r.Body.String(), http.StatusForbidden, "permission_denied")
}
