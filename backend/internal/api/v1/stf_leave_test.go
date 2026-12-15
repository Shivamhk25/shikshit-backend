package apiv1_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type staffLeaveOut struct {
	ID, UserID, StaffName, LeaveTypeID, LeaveType, FirstDay, LastDay, Reason, Status string
	HalfDay                                                                          bool
	Days                                                                             float64
	DecisionNote, DecidedAt                                                          *string
}

type balanceOut struct {
	LeaveTypeID, Code         string
	Year                      int
	AnnualDays, RemainingDays *float64
	UsedDays, PendingDays     float64
}

func staffLeaveBody(typeID, first, last string, half bool, reason string) string {
	return fmt.Sprintf(`{"leaveTypeId":%q,"firstDay":%q,"lastDay":%q,"halfDay":%t,"reason":%q}`, typeID, first, last, half, reason)
}

func (s usersStack) staffLeaveTypes(t *testing.T, tok string) map[string]balanceOut {
	t.Helper()
	rec := s.do(http.MethodGet, alphaHost, "/me/staff-leave/balances", tok, "")
	want(t, rec, http.StatusOK, "")
	out := map[string]balanceOut{}
	for _, b := range decode[struct{ Items []balanceOut }](t, rec).Items {
		out[b.Code] = b
	}
	return out
}

// TestStaffLeaveFollowsTheRules: staff only (Parent and Student 403); own records only (another staff member's request
// id is 404 even for Admin); first day at most 7 days back; no overlap with a pending or approved request; a request
// over the allowance is refused; the requester cannot decide their own request (Admin included), HR manager can;
// approval moves the balance; rejected and withdrawn days are free again; the reason stays out of the approval
// summary and the audit trail; HR's all-staff list is audited and needs hrp.employee_leaves.view.
func TestStaffLeaveFollowsTheRules(t *testing.T) {
	s := newStaffStack(t)
	if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'hrp')`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	ist, _ := time.LoadLocation("Asia/Kolkata")
	base := time.Now().In(ist)
	if base.Month() == time.December && base.Day() > 26 { // keep the test inside one calendar year
		base = base.AddDate(0, 0, -6)
	}
	d := func(n int) string { return base.AddDate(0, 0, n).Format("2006-01-02") }
	admin := s.signIn(t, alphaHost, "admin", password)
	tara, taraTok := s.roleUser(t, "tara", "teacher")
	_, ravi := s.roleUser(t, "ravi", "teacher")
	hrID, hr := s.roleUser(t, "hrm", "hr_manager")
	_, parent := s.roleUser(t, "pat", "parent")
	nostf := s.docUser(t, "nostf", map[string]string{"iam.users.view": "tenant"})

	// Parent, Student and an account without the permission: 403 everywhere
	for _, tok := range []string{parent, nostf} {
		want(t, s.do(http.MethodGet, alphaHost, "/me/staff-leave/balances", tok, ""), http.StatusForbidden, "permission_denied")
		want(t, s.do(http.MethodGet, alphaHost, "/me/staff-leave-requests", tok, ""), http.StatusForbidden, "permission_denied")
		want(t, s.do(http.MethodPost, alphaHost, "/me/staff-leave-requests", tok, staffLeaveBody(tara, d(1), d(1), false, "x")), http.StatusForbidden, "permission_denied")
	}
	// the module off: the screens do not exist
	want(t, s.do(http.MethodGet, betaHost, "/me/staff-leave/balances", s.signIn(t, betaHost, "betaadmin", password), ""), http.StatusNotFound, "not_found")

	// without the HR module nobody could decide, so the feature is off for the staff member too
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'hrp'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/me/staff-leave/balances", taraTok, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, "/me/staff-leave-requests", taraTok, ""), http.StatusNotFound, "not_found")
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = true WHERE tenant_id = $1 AND module_code = 'hrp'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	taraTok = s.signIn(t, alphaHost, "tara", password)

	types := s.staffLeaveTypes(t, taraTok)
	if len(types) != 3 || types["CASUAL"].AnnualDays != nil || types["SICK"].RemainingDays != nil {
		t.Fatalf("default types = %+v", types)
	}
	casual, sick := types["CASUAL"].LeaveTypeID, types["SICK"].LeaveTypeID

	// rules on the dates
	post := func(tok, body string) *httptest.ResponseRecorder {
		return s.do(http.MethodPost, alphaHost, "/me/staff-leave-requests", tok, body)
	}
	for code, body := range map[string]string{
		"too_far_back":     staffLeaveBody(casual, d(-8), d(-8), false, "Fever"),
		"before_first_day": staffLeaveBody(casual, d(3), d(2), false, "Fever"),
		"crosses_year":     staffLeaveBody(casual, fmt.Sprintf("%d-12-31", base.Year()), fmt.Sprintf("%d-01-01", base.Year()+1), false, "Trip"),
		"half_day_one_day": staffLeaveBody(casual, d(1), d(2), true, "Dentist"),
	} {
		rec := post(taraTok, body)
		want(t, rec, http.StatusBadRequest, "validation_failed")
		fieldCode(t, rec.Body.String(), code)
	}
	want(t, post(taraTok, staffLeaveBody("00000000-0000-0000-0000-000000000001", d(1), d(1), false, "x")), http.StatusNotFound, "not_found")

	rec := post(taraTok, staffLeaveBody(casual, d(1), d(2), false, "Family wedding"))
	want(t, rec, http.StatusCreated, "")
	r1 := decode[staffLeaveOut](t, rec)
	if r1.Status != "pending" || r1.UserID != tara || r1.Days != 2 || r1.LeaveType != "Casual leave" || r1.StaffName != "Legal tara" || r1.DecidedAt != nil {
		t.Fatalf("created = %+v", r1)
	}
	var approvalID, summary string
	if err := s.adm.QueryRow(bg, `SELECT r.id::text, r.summary FROM staff_leave_requests l JOIN approval_requests r ON r.id = l.approval_request_id WHERE l.id = $1::uuid`, r1.ID).Scan(&approvalID, &summary); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(summary, "wedding") || !strings.Contains(summary, "Legal tara") {
		t.Fatalf("approval summary = %q", summary)
	}

	// overlap with a pending request, in any type, is refused
	want(t, post(taraTok, staffLeaveBody(sick, d(2), d(3), false, "Flu")), http.StatusConflict, "overlaps")
	want(t, post(taraTok, staffLeaveBody(casual, d(1), d(1), true, "Half")), http.StatusConflict, "overlaps")
	// someone else may take the same days
	want(t, post(ravi, staffLeaveBody(casual, d(1), d(2), false, "Trip")), http.StatusCreated, "")

	// own scope: nobody else sees or withdraws Tara's request, not even Admin
	for _, tok := range []string{ravi, admin, hr} {
		want(t, s.do(http.MethodPost, alphaHost, "/me/staff-leave-requests/"+r1.ID+"/withdraw", tok, ""), http.StatusNotFound, "not_found")
		list := decode[struct{ Items []staffLeaveOut }](t, s.do(http.MethodGet, alphaHost, "/me/staff-leave-requests", tok, ""))
		for _, x := range list.Items {
			if x.UserID == tara {
				t.Fatalf("another staff member's request in my list: %+v", x)
			}
		}
	}
	// teachers cannot read the all-staff list, HR and Admin can
	want(t, s.do(http.MethodGet, alphaHost, "/staff-leave-requests", taraTok, ""), http.StatusForbidden, "permission_denied")
	allRec := s.do(http.MethodGet, alphaHost, "/staff-leave-requests?status=pending", hr, "")
	want(t, allRec, http.StatusOK, "")
	all := decode[struct{ Items []staffLeaveOut }](t, allRec)
	if len(all.Items) != 2 {
		t.Fatalf("HR list = %+v", all.Items)
	}
	if got := decode[struct{ Items []staffLeaveOut }](t, s.do(http.MethodGet, alphaHost, "/staff-leave-requests?userId="+tara, admin, "")); len(got.Items) != 1 || got.Items[0].ID != r1.ID {
		t.Fatalf("list of one person = %+v", got.Items)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/staff-leave-requests?userId=nope", hr, ""), http.StatusBadRequest, "")

	// nobody decides their own request: a teacher cannot decide at all, Admin cannot decide their own, HR can decide Tara's
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+approvalID+"/approve", taraTok, `{"comment":"ok"}`), http.StatusForbidden, "")
	adminTypes := s.staffLeaveTypes(t, admin)
	rec = post(admin, staffLeaveBody(adminTypes["CASUAL"].LeaveTypeID, d(4), d(4), false, "Own"))
	want(t, rec, http.StatusCreated, "")
	adminReq := decode[staffLeaveOut](t, rec)
	var adminApproval string
	if err := s.adm.QueryRow(bg, `SELECT approval_request_id::text FROM staff_leave_requests WHERE id = $1::uuid`, adminReq.ID).Scan(&adminApproval); err != nil {
		t.Fatal(err)
	}
	if rec := s.do(http.MethodPost, alphaHost, "/approvals/"+adminApproval+"/approve", admin, `{"comment":"self"}`); rec.Code == http.StatusOK {
		t.Fatalf("a requester approved their own leave: %s", rec.Body)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+adminApproval+"/approve", hr, `{"comment":"fine"}`), http.StatusOK, "")

	// the allowance is a setting: 3 days for casual leave. Tara has 2 pending, so 1 remains
	if _, err := s.adm.Exec(bg, `UPDATE staff_leave_types SET annual_days = 3 WHERE tenant_id = $1 AND code = 'CASUAL'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	b := s.staffLeaveTypes(t, taraTok)["CASUAL"]
	if b.RemainingDays == nil || *b.RemainingDays != 1 || b.PendingDays != 2 || b.UsedDays != 0 || b.Year != base.Year() {
		t.Fatalf("balance with 2 pending = %+v", b)
	}
	want(t, post(taraTok, staffLeaveBody(casual, d(3), d(4), false, "Too long")), http.StatusConflict, "insufficient_balance")
	want(t, post(taraTok, staffLeaveBody(sick, d(3), d(4), false, "Unlimited type")), http.StatusCreated, "")

	// approval by HR: the balance moves from pending to used
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+approvalID+"/approve", hr, `{"comment":"Approved"}`), http.StatusOK, "")
	b = s.staffLeaveTypes(t, taraTok)["CASUAL"]
	if b.UsedDays != 2 || b.PendingDays != 0 || *b.RemainingDays != 1 {
		t.Fatalf("balance after approval = %+v", b)
	}
	own := decode[struct{ Items []staffLeaveOut }](t, s.do(http.MethodGet, alphaHost, "/me/staff-leave-requests", taraTok, ""))
	if len(own.Items) != 2 || own.Items[1].ID != r1.ID || own.Items[1].Status != "approved" || own.Items[1].DecisionNote == nil || *own.Items[1].DecisionNote != "Approved" {
		t.Fatalf("own list = %+v", own.Items)
	}
	// an approved request cannot be withdrawn and still blocks its days
	want(t, s.do(http.MethodPost, alphaHost, "/me/staff-leave-requests/"+r1.ID+"/withdraw", taraTok, ""), http.StatusConflict, "not_pending")
	want(t, post(taraTok, staffLeaveBody(casual, d(1), d(1), false, "Again")), http.StatusConflict, "overlaps")

	// a half day counts 0.5; rejected frees the days; withdraw is the owner's, once
	rec = post(taraTok, staffLeaveBody(casual, d(0), d(0), true, "Dentist"))
	want(t, rec, http.StatusCreated, "")
	half := decode[staffLeaveOut](t, rec)
	if !half.HalfDay || half.Days != 0.5 {
		t.Fatalf("half day = %+v", half)
	}
	rec = s.do(http.MethodPost, alphaHost, "/me/staff-leave-requests/"+half.ID+"/withdraw", taraTok, "")
	want(t, rec, http.StatusOK, "")
	if w := decode[staffLeaveOut](t, rec); w.Status != "withdrawn" || w.DecidedAt == nil {
		t.Fatalf("withdrawn = %+v", w)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/me/staff-leave-requests/"+half.ID+"/withdraw", taraTok, ""), http.StatusConflict, "not_pending")
	rec = post(taraTok, staffLeaveBody(casual, d(0), d(0), false, "Retry"))
	want(t, rec, http.StatusCreated, "")
	retry := decode[staffLeaveOut](t, rec)
	var retryApproval string
	if err := s.adm.QueryRow(bg, `SELECT approval_request_id::text FROM staff_leave_requests WHERE id = $1::uuid`, retry.ID).Scan(&retryApproval); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/approvals/"+retryApproval+"/reject", hr, `{"comment":"Exams"}`), http.StatusOK, "")
	if b = s.staffLeaveTypes(t, taraTok)["CASUAL"]; b.UsedDays != 2 || b.PendingDays != 0 {
		t.Fatalf("balance after reject = %+v", b)
	}
	want(t, post(taraTok, staffLeaveBody(casual, d(0), d(0), false, "After reject")), http.StatusCreated, "")

	// audited reads and changes; the reason is never in the trail
	for _, c := range []struct {
		action, actor string
	}{{"stf.my_leave.read", tara}, {"stf.my_leave.balances.read", tara}, {"stf.my_leave.create", tara}, {"stf.leave_requests.approved", hrID}, {"stf.leave_requests.read", hrID}} {
		var n int
		if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = $1 AND actor_id = $2::uuid`, c.action, c.actor).Scan(&n); err != nil || n == 0 {
			t.Fatalf("no audit row %s by %s (%v)", c.action, c.actor, err)
		}
	}
	var leaked int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'stf.%leave%' AND (before::text ~* 'wedding|dentist|fever' OR after::text ~* 'wedding|dentist|fever')`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("audit carries the reason: %d (%v)", leaked, err)
	}
	// an inactive type is not offered
	if _, err := s.adm.Exec(bg, `UPDATE staff_leave_types SET active = false WHERE tenant_id = $1 AND code = 'SICK'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	want(t, post(ravi, staffLeaveBody(sick, d(4), d(4), false, "x")), http.StatusNotFound, "not_found")
}
