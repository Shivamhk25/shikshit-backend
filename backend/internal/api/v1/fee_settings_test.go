package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestFeeElectionScope: a school records elections per year (the default) or per fee schedule. Only the Admin
// chooses, and only while there are no elections. Per schedule, an election names a schedule of its year that bills the
// fee type, and only that schedule bills it (counter and register agree); per year, naming a schedule is refused.
func TestFeeElectionScope(t *testing.T) {
	s := newAccessStack(t)
	boss, acct := s.signIn(t, "boss").AccessToken, s.signIn(t, "acct").AccessToken
	mk := func(tok, path, b string) string {
		t.Helper()
		rec := s.call("POST", path, tok, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	type settings struct {
		ElectionScope string
		Locked        bool
	}
	get := func() settings {
		t.Helper()
		r := s.call("GET", "/fee-settings", acct, "")
		if r.Code != http.StatusOK {
			t.Fatalf("settings = %d %s", r.Code, r.Body)
		}
		return decode[settings](t, r)
	}
	if got := get(); got != (settings{"year", false}) {
		t.Errorf("default = %+v", got)
	}
	year := mk(boss, "/academic-years", `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	class := mk(boss, "/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	sec := mk(boss, "/sections", `{"code":"A","name":"A"}`)
	mk(boss, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, sec))
	kid := mk(boss, "/students", `{"registrationCode":"1","firstName":"Ravi","gender":"male","dateOfBirth":"2015-06-01","admissionDate":"2020-01-10"}`)
	mk(boss, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q,"rollNumber":"1"}`, kid, year, class, sec))
	cat := mk(acct, "/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	tf := mk(acct, "/fee-types", fmt.Sprintf(`{"code":"TF","name":"Tuition","categoryId":%q,"frequency":"once","applicability":"all"}`, cat))
	bus := mk(acct, "/fee-types", fmt.Sprintf(`{"code":"BUS","name":"Bus","categoryId":%q,"frequency":"once","applicability":"optional"}`, cat))
	if r := s.call("PUT", "/fee-structures", acct, fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[{"feeTypeId":%q,"amount":250000},{"feeTypeId":%q,"amount":80000}]}`, year, class, tf, bus)); r.Code != http.StatusOK {
		t.Fatalf("structure = %d %s", r.Code, r.Body)
	}
	term := func(name, start, fees string) string {
		return mk(acct, "/fee-schedules", fmt.Sprintf(`{"yearId":%q,"name":%q,"startDate":%q,"endDate":"2027-03-31","dueDate":%q,"feeTypeIds":[%s]}`, year, name, start, start, fees))
	}
	t1, t2 := term("Term 1", "2026-04-10", fmt.Sprintf("%q,%q", tf, bus)), term("Term 2", "2026-10-10", fmt.Sprintf("%q,%q", tf, bus))
	t3 := term("Term 3", "2027-01-10", fmt.Sprintf("%q", tf))
	el := func(schedule string) string {
		sc := "null"
		if schedule != "" {
			sc = fmt.Sprintf("%q", schedule)
		}
		return fmt.Sprintf(`{"studentId":%q,"feeTypeId":%q,"yearId":%q,"scheduleId":%s,"electedOn":"2026-04-02"}`, kid, bus, year, sc)
	}

	// per year (the default): no schedule allowed
	r := s.call("POST", "/student-fee-elections", acct, el(t1))
	wantCode(t, "a schedule per year", r, r.Body.String(), http.StatusBadRequest, "not_allowed")

	// only the Admin chooses
	if r := s.call("PUT", "/fee-settings", acct, `{"electionScope":"schedule"}`); r.Code != http.StatusForbidden {
		t.Errorf("accountant sets the scope = %d, want 403", r.Code)
	}
	if r := s.call("PUT", "/fee-settings", s.signIn(t, "pria").AccessToken, `{"electionScope":"year"}`); r.Code != http.StatusOK {
		t.Errorf("principal sets the scope = %d, want 200", r.Code)
	}
	if r := s.call("PUT", "/fee-settings", boss, `{"electionScope":"term"}`); r.Code != http.StatusBadRequest {
		t.Errorf("an unknown scope = %d, want 400", r.Code)
	}
	if r := s.call("PUT", "/fee-settings", boss, `{"electionScope":"schedule"}`); r.Code != http.StatusOK || decode[settings](t, r) != (settings{"schedule", false}) {
		t.Fatalf("set schedule = %d %s", r.Code, r.Body)
	}

	// per schedule: a schedule of the year that bills the fee type
	for name, c := range map[string]struct{ body, code string }{
		"no schedule":            {el(""), "required"},
		"a schedule without BUS": {el(t3), "not_in_schedule"},
	} {
		r := s.call("POST", "/student-fee-elections", acct, c.body)
		wantCode(t, name, r, r.Body.String(), http.StatusBadRequest, c.code)
	}
	mk(acct, "/student-fee-elections", el(t1))
	r = s.call("POST", "/student-fee-elections", acct, el(t1))
	wantCode(t, "the same schedule twice", r, r.Body.String(), http.StatusBadRequest, "duplicate")
	due := func(schedule string) int {
		t.Helper()
		r := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=2026-04-05", schedule, kid), acct, "")
		return decode[struct{ TotalDue int }](t, r).TotalDue
	}
	billed := func(schedule string) int {
		t.Helper()
		r := s.call("GET", "/fee-collection-register?asOf=2026-04-05&scheduleId="+schedule, acct, "")
		return decode[struct{ Totals struct{ Billed int } }](t, r).Totals.Billed
	}
	if d1, d2, b1, b2 := due(t1), due(t2), billed(t1), billed(t2); d1 != 330000 || d2 != 250000 || b1 != d1 || b2 != d2 {
		t.Errorf("Term 1 due %d billed %d (want 330000), Term 2 due %d billed %d (want 250000)", d1, b1, d2, b2)
	}
	mk(acct, "/student-fee-elections", el(t2))
	if d2, b2 := due(t2), billed(t2); d2 != 330000 || b2 != 330000 {
		t.Errorf("Term 2 after electing it = %d / %d, want 330000", d2, b2)
	}
	if r := s.call("GET", "/student-fee-elections?scheduleId="+t2, acct, ""); !strings.Contains(r.Body.String(), `"scheduleName":"Term 2"`) || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("elections of Term 2 = %s", r.Body)
	}

	// elections exist: the scope is locked (choosing the same one is fine)
	if got := get(); got != (settings{"schedule", true}) {
		t.Errorf("locked = %+v", got)
	}
	r = s.call("PUT", "/fee-settings", boss, `{"electionScope":"year"}`)
	wantCode(t, "change with elections", r, r.Body.String(), http.StatusBadRequest, "elections_exist")
	if r := s.call("PUT", "/fee-settings", boss, `{"electionScope":"schedule"}`); r.Code != http.StatusOK {
		t.Errorf("the same scope = %d, want 200", r.Code)
	}
	var audited int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'fee_settings.election_scope'`).Scan(&audited)
	if audited != 1 {
		t.Errorf("scope audit rows = %d, want 1", audited)
	}
}
