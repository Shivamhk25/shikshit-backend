package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type leaveOut struct {
	ID, Code, StudentID, StudentName, FirstDayAway, LastDayAway, Reason, Status string
	DecisionNote                                                                *string
	RequestedAt                                                                 string
	DecidedAt                                                                   *string
}

type leaveFixture struct {
	slfFixture
	mapC, mapD string // class sections of this year: tara sits in C
	day        func(n int) string
}

// leaveFixture adds a year around today with class 7 sections C and D; tara (parent1's child) is enrolled in 7 C.
func (s usersStack) leaveFixture(t *testing.T) leaveFixture {
	t.Helper()
	f := leaveFixture{slfFixture: s.slfFixture(t)}
	alpha := s.tenant["alpha"]
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := s.adm.QueryRow(bg, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	ist, _ := time.LoadLocation("Asia/Kolkata")
	today := time.Now().In(ist)
	f.day = func(n int) string { return today.AddDate(0, 0, n).Format("2006-01-02") }
	year := one(`INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'LV', 'Leave year', $2::date, $3::date) RETURNING id::text`,
		alpha, f.day(-400), f.day(400))
	class := one(`INSERT INTO classes (tenant_id, code, name) VALUES ($1, '7', 'Class 7') RETURNING id::text`, alpha)
	secC := one(`INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'C', 'Section C') RETURNING id::text`, alpha)
	secD := one(`INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'D', 'Section D') RETURNING id::text`, alpha)
	mapping := func(sec string) string {
		return one(`INSERT INTO class_section_mappings (tenant_id, year_id, class_id, section_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, alpha, year, class, sec)
	}
	f.mapC, f.mapD = mapping(secC), mapping(secD)
	one(`INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid) RETURNING id::text`,
		alpha, f.student["tara"], year, class, secC)
	return f
}

// teacher adds a user with the institute's Teacher role (att.*.* on class sections) assigned to one class section.
func (s usersStack) teacher(t *testing.T, name, mapping string) string {
	t.Helper()
	alpha := s.tenant["alpha"]
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash)
		SELECT $1::uuid, $2::text, $2::text, 'active', password_hash FROM users WHERE id = $3::uuid RETURNING id::text`, alpha, name, s.ids["admin"]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2::uuid, id FROM roles WHERE tenant_id = $1 AND code = 'teacher'`,
		`INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref) VALUES ($1, $2::uuid, 'class_section', $3)`,
	} {
		args := []any{alpha, id}
		if strings.Contains(q, "$3") {
			args = append(args, mapping)
		}
		if _, err := s.adm.Exec(bg, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	s.ids[name] = id
	return s.signIn(t, alphaHost, name, password)
}

func leaveBody(student, first, last, reason string) string {
	return fmt.Sprintf(`{"studentId":%q,"firstDayAway":%q,"lastDayAway":%q,"reason":%q}`, student, first, last, reason)
}

func (s usersStack) leaveRow(t *testing.T, id string) (approvalID, approvalStatus, stage string, reportGone bool) {
	t.Helper()
	if err := s.adm.QueryRow(bg, `SELECT l.approval_request_id::text, r.status, ar.stage, ar.deleted_at IS NOT NULL FROM student_leave_requests l
		JOIN approval_requests r ON r.id = l.approval_request_id JOIN student_absence_reports ar ON ar.id = l.absence_report_id
		WHERE l.id = $1::uuid`, id).Scan(&approvalID, &approvalStatus, &stage, &reportGone); err != nil {
		t.Fatal(err)
	}
	return
}

func fieldCode(t *testing.T, body, code string) {
	t.Helper()
	if !strings.Contains(body, `"code":"`+code+`"`) {
		t.Fatalf("want field error %q: %s", code, body)
	}
}

// TestLeaveRequestsFollowTheRules: a parent asks for leave for their own child only (404 for another family's, 403
// without the permission); the first day is at most 7 days back; days may not overlap a pending or approved request;
// the request writes an absence report and an approval scoped to the child's class section, which the parent cannot
// decide, a teacher of another section cannot either, and the class's teacher can. Approved ⇒ excused, rejected ⇒
// not excused, withdrawn (only while pending, only by the asker) ⇒ the approval is cancelled and the report removed.
func TestLeaveRequestsFollowTheRules(t *testing.T) {
	s := newUsersStack(t)
	f := s.leaveFixture(t)
	d := f.day
	tara := f.student["tara"]
	parent1 := s.signIn(t, alphaHost, "parent1", password)
	parent2 := s.signIn(t, alphaHost, "parent2", password)
	plain := s.signIn(t, alphaHost, "plain", password)
	admin := s.signIn(t, alphaHost, "admin", password)
	teacherC, teacherD := s.teacher(t, "teacherc", f.mapC), s.teacher(t, "teacherd", f.mapD)

	// migration 000105 names the two leave permissions on the Parent and Student templates (besides slf.*.*)
	var named int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		WHERE r.tenant_id = $1 AND r.code IN ('parent', 'student') AND rp.permission_code IN ('slf.leave_and.view', 'slf.leave_and.create')`, s.tenant["alpha"]).Scan(&named); err != nil || named != 4 {
		t.Fatalf("named leave grants = %d, %v; want 4", named, err)
	}

	// no permission: 403 on every operation
	want(t, s.do(http.MethodGet, alphaHost, "/me/leave-requests", plain, ""), http.StatusForbidden, "")
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests", plain, leaveBody(tara, d(1), d(1), "Trip")), http.StatusForbidden, "")
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests/"+tara+"/withdraw", plain, ""), http.StatusForbidden, "")
	// another family's child: 404
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent2, leaveBody(tara, d(1), d(1), "Trip")), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, "/me/leave-requests?studentId="+tara, parent2, ""), http.StatusNotFound, "not_found")

	// 7 days back at most (India date); the last day not before the first
	rec := s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(-8), d(-6), "Fever"))
	want(t, rec, http.StatusBadRequest, "validation_failed")
	fieldCode(t, rec.Body.String(), "too_far_back")
	rec = s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(3), d(2), "Fever"))
	want(t, rec, http.StatusBadRequest, "validation_failed")
	fieldCode(t, rec.Body.String(), "before_first_day")

	rec = s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(-7), d(-6), "Fever"))
	want(t, rec, http.StatusCreated, "")
	r1 := decode[leaveOut](t, rec)
	if r1.Status != "pending" || r1.StudentName != "tara" || r1.FirstDayAway != d(-7) || r1.LastDayAway != d(-6) || r1.Reason != "Fever" ||
		!strings.HasPrefix(r1.Code, "ABS-") || r1.DecisionNote != nil || r1.DecidedAt != nil {
		t.Fatalf("created = %+v", r1)
	}
	a1, st, stage, gone := s.leaveRow(t, r1.ID)
	if st != "pending" || stage != "reported" || gone {
		t.Fatalf("approval %s, report %s gone=%v", st, stage, gone)
	}
	var excuse bool
	var reporter, scopeType, scopeRef, summary, title string
	if err := s.adm.QueryRow(bg, `SELECT ar.excuse_requested, ar.reported_by, r.scope_type, r.scope_ref, r.summary, r.type_key FROM student_leave_requests l
		JOIN approval_requests r ON r.id = l.approval_request_id JOIN student_absence_reports ar ON ar.id = l.absence_report_id WHERE l.id = $1::uuid`, r1.ID).
		Scan(&excuse, &reporter, &scopeType, &scopeRef, &summary, &title); err != nil {
		t.Fatal(err)
	}
	if !excuse || reporter != "parent1" || scopeType != "class_section" || scopeRef != f.mapC || title != "student.leave" || strings.Contains(summary, "Fever") {
		t.Fatalf("report/approval = %v %q %s %s %q %s", excuse, reporter, scopeType, scopeRef, summary, title)
	}

	// overlapping a pending request: 409; the next week is fine
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(-6), d(-5), "Again")), http.StatusConflict, "overlaps")
	rec = s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(1), d(2), "Wedding"))
	want(t, rec, http.StatusCreated, "")
	r2 := decode[leaveOut](t, rec)

	// the parent cannot decide their own request, nor a teacher of another section; the class's teacher can
	if rec := s.do(http.MethodPost, alphaHost, "/approvals/"+a1+"/approve", parent1, `{"comment":"ok"}`); rec.Code == http.StatusOK {
		t.Fatalf("parent approved own request: %s", rec.Body)
	}
	if rec := s.do(http.MethodPost, alphaHost, "/approvals/"+a1+"/approve", teacherD, `{"comment":"ok"}`); rec.Code == http.StatusOK {
		t.Fatalf("teacher of another section approved: %s", rec.Body)
	}
	if _, st, _, _ := s.leaveRow(t, r1.ID); st != "pending" {
		t.Fatalf("approval = %s after refused decisions", st)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+a1+"/approve", teacherC, `{"comment":"Get well soon"}`), http.StatusOK, "")
	if _, st, stage, _ := s.leaveRow(t, r1.ID); st != "approved" || stage != "excused" {
		t.Fatalf("approved: approval %s, report %s", st, stage)
	}
	// an approved request can no longer be withdrawn and still blocks its days
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests/"+r1.ID+"/withdraw", parent1, ""), http.StatusConflict, "not_pending")
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(-6), d(-6), "Again")), http.StatusConflict, "overlaps")

	// rejected ⇒ not excused, and its days are free again
	a2, _, _, _ := s.leaveRow(t, r2.ID)
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+a2+"/reject", admin, `{"comment":"Exams that week"}`), http.StatusOK, "")
	if _, st, stage, _ := s.leaveRow(t, r2.ID); st != "rejected" || stage != "not_excused" {
		t.Fatalf("rejected: approval %s, report %s", st, stage)
	}
	rec = s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(2), d(2), "Wedding, one day"))
	want(t, rec, http.StatusCreated, "")
	r3 := decode[leaveOut](t, rec)

	// withdraw: another family 404, the asker 200 (approval cancelled, report removed), then 409
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests/"+r3.ID+"/withdraw", parent2, ""), http.StatusNotFound, "not_found")
	rec = s.do(http.MethodPost, alphaHost, "/me/leave-requests/"+r3.ID+"/withdraw", parent1, "")
	want(t, rec, http.StatusOK, "")
	if w := decode[leaveOut](t, rec); w.Status != "withdrawn" || w.DecidedAt == nil {
		t.Fatalf("withdrawn = %+v", w)
	}
	if _, st, _, gone := s.leaveRow(t, r3.ID); st != "cancelled" || !gone {
		t.Fatalf("withdrawn: approval %s, report gone %v", st, gone)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests/"+r3.ID+"/withdraw", parent1, ""), http.StatusConflict, "not_pending")

	// the list: newest first, with the decision note; another family sees none of it
	rec = s.do(http.MethodGet, alphaHost, "/me/leave-requests?studentId="+tara, parent1, "")
	want(t, rec, http.StatusOK, "")
	list := decode[struct{ Items []leaveOut }](t, rec).Items
	if len(list) != 3 || list[0].ID != r3.ID || list[1].Status != "rejected" || list[2].Status != "approved" ||
		list[2].DecisionNote == nil || *list[2].DecisionNote != "Get well soon" || list[2].DecidedAt == nil {
		t.Fatalf("list = %+v", list)
	}
	if n := s.audits(t, "slf.leave_requests.read", "parent1", tara); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}
	rec = s.do(http.MethodGet, alphaHost, "/me/leave-requests", parent1, "")
	want(t, rec, http.StatusOK, "")
	if n := len(decode[struct{ Items []leaveOut }](t, rec).Items); n != 3 {
		t.Fatalf("all children = %d, want 3", n)
	}
	rec = s.do(http.MethodGet, alphaHost, "/me/leave-requests", parent2, "")
	want(t, rec, http.StatusOK, "")
	if n := len(decode[struct{ Items []leaveOut }](t, rec).Items); n != 0 {
		t.Fatalf("other family sees %d", n)
	}

	// a school that takes the Parent role away turns leave requests off: 403
	if _, err := s.adm.Exec(bg, `DELETE FROM user_roles WHERE user_id = $1::uuid`, s.ids["parent1"]); err != nil {
		t.Fatal(err)
	}
	parent1 = s.signIn(t, alphaHost, "parent1", password)
	want(t, s.do(http.MethodPost, alphaHost, "/me/leave-requests", parent1, leaveBody(tara, d(5), d(5), "Trip")), http.StatusForbidden, "")
}

// TestTheCalendarShowsLeaveDays: marked days covered by a pending or approved leave request carry leave (approved
// wins); withdrawn and rejected requests do not show.
func TestTheCalendarShowsLeaveDays(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	asha, alpha := f.student["asha"], s.tenant["alpha"]
	leave := func(first, last, status string) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `WITH ar AS (INSERT INTO student_absence_reports (tenant_id, student_id, reason, first_day_away, last_day_away)
				VALUES ($1, $2::uuid, 'Leave', $3::date, $4::date) RETURNING id)
			INSERT INTO student_leave_requests (tenant_id, student_id, absence_report_id, first_day_away, last_day_away, reason, status, requested_by)
			SELECT $1, $2::uuid, ar.id, $3::date, $4::date, 'Leave', $5, $6::uuid FROM ar`, alpha, asha, first, last, status, s.ids["parent1"]); err != nil {
			t.Fatal(err)
		}
	}
	leave("2025-06-02", "2025-06-03", "approved")
	leave("2025-06-03", "2025-06-04", "pending")
	leave("2025-05-31", "2025-05-31", "withdrawn")
	leave("2025-06-30", "2025-06-30", "rejected")
	parent := s.signIn(t, alphaHost, "parent1", password)
	rec := s.do(http.MethodGet, alphaHost, calendarPath(asha, "2025-06"), parent, "")
	want(t, rec, http.StatusOK, "")
	got := map[string]string{}
	for _, d := range decode[struct {
		Days []struct {
			Date  string
			Leave *string
		}
	}](t, rec).Days {
		got[d.Date] = "null"
		if d.Leave != nil {
			got[d.Date] = *d.Leave
		}
	}
	for day, w := range map[string]string{"2025-06-02": "approved", "2025-06-03": "approved", "2025-06-04": "pending", "2025-06-30": "null"} {
		if got[day] != w {
			t.Errorf("%s leave = %q, want %q (all %v)", day, got[day], w, got)
		}
	}
	rec = s.do(http.MethodGet, alphaHost, calendarPath(asha, "2025-05"), parent, "")
	want(t, rec, http.StatusOK, "")
	if !strings.Contains(rec.Body.String(), `"leave":null`) || strings.Contains(rec.Body.String(), `"leave":"`) {
		t.Fatalf("withdrawn leave shows: %s", rec.Body)
	}
}
