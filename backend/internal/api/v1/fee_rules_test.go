package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
)

// TestConcessionsSchedulesAndLateFeeRules: the Accountant manages concession types, fee schedules and late fee rules;
// the Principal reads them; a Teacher is refused. Money is in paise and percentages in basis points (at most 100%).
// A schedule's period is inside its year and its due date inside the period; schedules and rules list active fee
// types, saved with the record in one transaction; a fee type they use cannot be deleted.
func TestConcessionsSchedulesAndLateFeeRules(t *testing.T) {
	s := newAccessStack(t)
	acct, pria, tina := s.signIn(t, "acct").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "tina").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, acct, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	want := func(name string, rec interface{ Result() *http.Response }, code int) {
		t.Helper()
		if got := rec.Result().StatusCode; got != code {
			t.Errorf("%s = %d, want %d", name, got, code)
		}
	}
	var yearID string
	boss := s.signIn(t, "boss").AccessToken
	if r := s.call("POST", "/academic-years", boss, `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`); r.Code == http.StatusCreated {
		yearID = decode[idBody](t, r).ID
	} else {
		t.Fatalf("year = %d %s", r.Code, r.Body)
	}
	cat := mk("/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	ftype := func(code string) string {
		return mk("/fee-types", fmt.Sprintf(`{"code":%q,"name":%q,"categoryId":%q,"frequency":"monthly","applicability":"all"}`, code, code, cat))
	}
	tuition, bus, gone := ftype("TF"), ftype("BUS"), ftype("OLD")
	if r := s.call("PUT", "/fee-types/"+gone, acct, fmt.Sprintf(`{"code":"OLD","name":"OLD","categoryId":%q,"frequency":"monthly","applicability":"all","status":"inactive"}`, cat)); r.Code != http.StatusOK {
		t.Fatalf("deactivate = %d %s", r.Code, r.Body)
	}

	// concession types
	want("fixed concession", s.call("POST", "/concession-types", acct, `{"code":"SIB","name":"Sibling","valueType":"fixed","defaultValue":50000}`), http.StatusCreated)
	want("percentage concession", s.call("POST", "/concession-types", acct, `{"code":"STF","name":"Staff ward","valueType":"percentage","defaultValue":2500,"rteOnly":false}`), http.StatusCreated)
	want("over 100%", s.call("POST", "/concession-types", acct, `{"code":"BAD","name":"x","valueType":"percentage","defaultValue":10001}`), http.StatusBadRequest)
	want("negative", s.call("POST", "/concession-types", acct, `{"code":"NEG","name":"x","valueType":"fixed","defaultValue":-1}`), http.StatusBadRequest)
	if r := s.call("GET", "/concession-types?valueType=percentage", pria, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("principal filtered list = %d %s", r.Code, r.Body)
	}

	// fee schedules
	sched := func(start, end, due string, types ...string) string {
		ids := ""
		for i, x := range types {
			if i > 0 {
				ids += ","
			}
			ids += fmt.Sprintf("%q", x)
		}
		return fmt.Sprintf(`{"yearId":%q,"name":"Term 1","startDate":%q,"endDate":%q,"dueDate":%q,"feeTypeIds":[%s]}`, yearID, start, end, due, ids)
	}
	rec := s.call("POST", "/fee-schedules", acct, sched("2026-04-01", "2026-06-30", "2026-04-10", tuition, bus, tuition))
	if rec.Code != http.StatusCreated {
		t.Fatalf("schedule = %d %s", rec.Code, rec.Body)
	}
	sc := decode[struct {
		ID       string
		FeeTypes []struct{ ID string }
	}](t, rec)
	if len(sc.FeeTypes) != 2 {
		t.Errorf("schedule fee types = %+v, want 2 (the repeat dropped)", sc.FeeTypes)
	}
	for name, b := range map[string]string{
		"due after end":     sched("2026-04-01", "2026-06-30", "2026-07-01", tuition),
		"end before start":  sched("2026-06-01", "2026-05-01", "2026-05-15", tuition),
		"outside the year":  sched("2026-03-01", "2026-04-30", "2026-04-10", tuition),
		"no fee types":      sched("2026-04-01", "2026-06-30", "2026-04-10"),
		"inactive fee type": sched("2026-04-01", "2026-06-30", "2026-04-10", tuition, gone),
		"unknown fee type":  sched("2026-04-01", "2026-06-30", "2026-04-10", "00000000-0000-4000-8000-000000000000"),
	} {
		want(name, s.call("POST", "/fee-schedules", acct, b), http.StatusBadRequest)
	}
	// a refused save keeps nothing: still one schedule
	if r := s.call("GET", "/fee-schedules", acct, ""); decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("schedules after refusals = %s", r.Body)
	}
	one := "/fee-schedules/" + sc.ID
	want("replace fee types", s.call("PUT", one, acct, sched("2026-04-01", "2026-06-30", "2026-04-15", bus)), http.StatusOK)
	if got := decode[struct{ FeeTypes []struct{ ID string } }](t, s.call("GET", one, pria, "")); len(got.FeeTypes) != 1 || got.FeeTypes[0].ID != bus {
		t.Errorf("after replace = %+v, want only the bus fee", got.FeeTypes)
	}
	if r := s.call("GET", "/fee-schedules?feeTypeId="+tuition, acct, ""); decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 0 {
		t.Errorf("filter by removed fee type = %s", r.Body)
	}

	// late fee rules
	rule := func(code, vt string, value int, cap string, types ...string) string {
		ids := ""
		for i, x := range types {
			if i > 0 {
				ids += ","
			}
			ids += fmt.Sprintf("%q", x)
		}
		return fmt.Sprintf(`{"code":%q,"daysAfterDue":10,"valueType":%q,"value":%d,"maxCap":%s,"feeTypeIds":[%s]}`, code, vt, value, cap, ids)
	}
	rec = s.call("POST", "/late-fee-rules", acct, rule("LF10", "percentage", 200, "50000", tuition))
	if rec.Code != http.StatusCreated {
		t.Fatalf("rule = %d %s", rec.Code, rec.Body)
	}
	if got := decode[struct{ Currency string }](t, rec); got.Currency != "INR" {
		t.Errorf("currency = %q", got.Currency)
	}
	for name, b := range map[string]string{
		"cap below fixed": rule("LF1", "fixed", 10000, "5000", tuition),
		"over 100%":       rule("LF2", "percentage", 10001, "null", tuition),
		"zero":            rule("LF3", "fixed", 0, "null", tuition),
		"no fee types":    rule("LF4", "fixed", 100, "null"),
		"duplicate code":  rule("lf10", "fixed", 100, "null", tuition),
	} {
		want(name, s.call("POST", "/late-fee-rules", acct, b), http.StatusBadRequest)
	}

	// a fee type still used cannot be deleted; an unused one can
	want("delete fee type used by a schedule", s.call("DELETE", "/fee-types/"+bus, acct, ""), http.StatusConflict)
	want("delete fee type used by a rule", s.call("DELETE", "/fee-types/"+tuition, acct, ""), http.StatusConflict)
	want("delete unused fee type", s.call("DELETE", "/fee-types/"+gone, acct, ""), http.StatusNoContent)
	want("delete schedule", s.call("DELETE", one, acct, ""), http.StatusNoContent)
	want("fee type free after its schedule is deleted", s.call("DELETE", "/fee-types/"+bus, acct, ""), http.StatusNoContent)

	// permissions
	for _, p := range []string{"/concession-types", "/fee-schedules", "/late-fee-rules"} {
		want("teacher "+p, s.call("GET", p, tina, ""), http.StatusForbidden)
		want("principal "+p, s.call("GET", p, pria, ""), http.StatusOK)
	}
	want("principal adds a rule", s.call("POST", "/late-fee-rules", pria, rule("LF9", "fixed", 100, "null", tuition)), http.StatusForbidden)
	want("principal adds a schedule", s.call("POST", "/fee-schedules", pria, sched("2026-07-01", "2026-09-30", "2026-07-10", tuition)), http.StatusForbidden)
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type IN ('concession_type', 'fee_schedule', 'late_fee_rule')`).Scan(&n)
	if n < 5 {
		t.Errorf("audit rows = %d, want at least 5", n)
	}
}
