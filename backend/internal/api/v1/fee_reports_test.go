package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
)

// TestFeeRegisterAndInsights: the register bills each student by the counter's rules (new students, optional fees by
// election, concessions) and its due equals the counter's dues; a cancelled payment counts nothing; filters, search and
// sort work and totals cover every match. The insights equal the register's totals, by class and schedule, with late
// fees as penalty, refunds and a month trend; the current year is the default. A Teacher is refused.
func TestFeeRegisterAndInsights(t *testing.T) {
	s := newAccessStack(t)
	boss, acct, pria, tina := s.signIn(t, "boss").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "tina").AccessToken
	mk := func(tok, path, b string) string {
		t.Helper()
		rec := s.call("POST", path, tok, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk(boss, "/academic-years", `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31","isCurrent":true}`)
	class := mk(boss, "/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	secA, secB := mk(boss, "/sections", `{"code":"A","name":"A"}`), mk(boss, "/sections", `{"code":"B","name":"B"}`)
	for _, sec := range []string{secA, secB} {
		mk(boss, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, sec))
	}
	enrol := func(code, name, admitted, sec string) string {
		kid := mk(boss, "/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01","admissionDate":%q}`, code, name, admitted))
		mk(boss, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q,"rollNumber":%q}`, kid, year, class, sec, code))
		return kid
	}
	asha, ravi, kabir := enrol("1", "Asha", "2026-04-05", secA), enrol("2", "Ravi", "2020-01-10", secA), enrol("3", "Kabir", "2020-01-10", secB)
	cat := mk(acct, "/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	ft := func(code, appl string, refundable bool) string {
		return mk(acct, "/fee-types", fmt.Sprintf(`{"code":%q,"name":%q,"categoryId":%q,"frequency":"once","applicability":%q,"isRefundable":%t}`, code, code+" fee", cat, appl, refundable))
	}
	tf, adm, bus := ft("TF", "all", false), ft("ADM", "new_students", false), ft("BUS", "optional", true)
	if r := s.call("PUT", "/fee-structures", acct, fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[{"feeTypeId":%q,"amount":250000},{"feeTypeId":%q,"amount":500000},{"feeTypeId":%q,"amount":80000}]}`, year, class, tf, adm, bus)); r.Code != http.StatusOK {
		t.Fatalf("structure = %d %s", r.Code, r.Body)
	}
	schedule := mk(acct, "/fee-schedules", fmt.Sprintf(`{"yearId":%q,"name":"Term 1","startDate":"2026-04-01","endDate":"2026-06-30","dueDate":"2026-04-10","feeTypeIds":[%q,%q,%q]}`, year, tf, adm, bus))
	mk(acct, "/late-fee-rules", fmt.Sprintf(`{"code":"LF","daysAfterDue":5,"valueType":"fixed","value":5000,"feeTypeIds":[%q]}`, tf))
	mk(acct, "/student-fee-elections", fmt.Sprintf(`{"studentId":%q,"feeTypeId":%q,"yearId":%q,"electedOn":"2026-04-02"}`, ravi, bus, year))
	staff := mk(acct, "/concession-types", `{"code":"STF","name":"Staff ward","valueType":"percentage","defaultValue":1000}`)
	mk(acct, "/student-concessions", fmt.Sprintf(`{"studentId":%q,"concessionTypeId":%q,"effectiveFrom":"2026-04-01","feeTypeIds":[%q]}`, ravi, staff, tf))
	pay := func(kid, key string, amount int, on string) string {
		t.Helper()
		r := s.postKeyed("/fee-collection/payments", acct, key, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":"cash","amount":%d,"paidOn":%q}`, kid, schedule, amount, on))
		if r.Code != http.StatusCreated {
			t.Fatalf("pay = %d %s", r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	pay(asha, "key-asha-0001", 300000, "2026-04-08")
	raviPaid := pay(ravi, "key-ravi-0001", 310000, "2026-04-20") // 305000 of fees plus the 5000 late fee
	kabirPaid := pay(kabir, "key-kabir-001", 100000, "2026-04-08")
	if r := s.postKeyed("/payment-refunds", acct, "key-cancel-kabir", fmt.Sprintf(`{"receiptId":%q,"kind":"cancellation","method":"cash","refundedOn":"2026-04-09","reason":"Entered twice"}`, kabirPaid)); r.Code != http.StatusCreated {
		t.Fatalf("cancel = %d %s", r.Code, r.Body)
	}
	if r := s.postKeyed("/payment-refunds", acct, "key-refund-ravi", fmt.Sprintf(`{"receiptId":%q,"kind":"refund","method":"cash","refundedOn":"2026-04-25","reason":"Bus stopped","lines":[{"feeTypeId":%q,"amount":20000}]}`, raviPaid, bus)); r.Code != http.StatusCreated {
		t.Fatalf("refund = %d %s", r.Code, r.Body)
	}

	type row struct {
		StudentID                          string `json:"studentId"`
		StudentName, Status                string
		Billed, Concession, Net, Paid, Due int
	}
	type totals struct{ Students, Billed, Concession, Net, Paid, Due int }
	type regPage struct {
		Items  []row
		Page   struct{ Total int }
		Totals totals
	}
	reg := func(tok, query string) regPage {
		t.Helper()
		r := s.call("GET", "/fee-collection-register?scheduleId="+schedule+query, tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("register%s = %d %s", query, r.Code, r.Body)
		}
		return decode[regPage](t, r)
	}
	all := reg(acct, "")
	want := map[string]row{
		asha:  {Status: "partial", Billed: 750000, Concession: 0, Net: 750000, Paid: 300000, Due: 450000},
		ravi:  {Status: "paid", Billed: 330000, Concession: 25000, Net: 305000, Paid: 305000, Due: 0},
		kabir: {Status: "unpaid", Billed: 250000, Concession: 0, Net: 250000, Paid: 0, Due: 250000},
	}
	if len(all.Items) != 3 {
		t.Fatalf("register = %+v", all)
	}
	for _, r := range all.Items {
		w := want[r.StudentID]
		if r.Status != w.Status || r.Billed != w.Billed || r.Concession != w.Concession || r.Net != w.Net || r.Paid != w.Paid || r.Due != w.Due {
			t.Errorf("%s = %+v, want %+v", r.StudentName, r, w)
		}
		// the register's due is the counter's due on a day with no late fee
		d := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=2026-04-09", schedule, r.StudentID), acct, "")
		if got := decode[struct{ TotalDue int }](t, d).TotalDue; got != r.Due {
			t.Errorf("%s: counter due %d, register due %d", r.StudentName, got, r.Due)
		}
	}
	wantTotals := totals{Students: 3, Billed: 1330000, Concession: 25000, Net: 1305000, Paid: 605000, Due: 700000}
	if all.Totals != wantTotals {
		t.Errorf("totals = %+v, want %+v", all.Totals, wantTotals)
	}
	if p := reg(pria, "&status=unpaid"); p.Page.Total != 1 || p.Items[0].StudentID != kabir || p.Totals.Due != 250000 {
		t.Errorf("unpaid = %+v", p)
	}
	if p := reg(acct, "&sectionId="+secA+"&sort=-due"); p.Page.Total != 2 || p.Items[0].StudentID != asha || p.Totals.Billed != 1080000 {
		t.Errorf("section A by due = %+v", p)
	}
	if p := reg(acct, "&q=Ravi&pageSize=1"); p.Page.Total != 1 || p.Items[0].StudentID != ravi {
		t.Errorf("search = %+v", p)
	}
	if p := reg(acct, "&pageSize=1&page=3"); len(p.Items) != 1 || p.Totals != wantTotals {
		t.Errorf("last page = %+v, want totals over every match", p)
	}
	if r := s.call("GET", "/fee-collection-register", acct, ""); r.Code != http.StatusBadRequest {
		t.Errorf("no schedule = %d, want 400", r.Code)
	}

	// insights: the same figures, with penalty, refunds and the trend
	type figures struct{ Billed, Concession, Net, Collected, Outstanding int }
	type dash struct {
		YearID                          string `json:"yearId"`
		Figures                         figures
		Penalty, Refunded, EfficiencyBp int
		ByClass, BySchedule             []struct {
			ID      string `json:"id"`
			Figures figures
		}
	}
	r := s.call("GET", "/fee-insights/dashboard", pria, "")
	if r.Code != http.StatusOK {
		t.Fatalf("dashboard = %d %s", r.Code, r.Body)
	}
	d := decode[dash](t, r)
	wantFig := figures{Billed: 1330000, Concession: 25000, Net: 1305000, Collected: 605000, Outstanding: 700000}
	if d.YearID != year || d.Figures != wantFig || d.Penalty != 5000 || d.Refunded != 20000 || d.EfficiencyBp != 4636 {
		t.Errorf("dashboard = %+v", d)
	}
	if len(d.ByClass) != 1 || d.ByClass[0].ID != class || d.ByClass[0].Figures != wantFig || len(d.BySchedule) != 1 || d.BySchedule[0].Figures != wantFig {
		t.Errorf("slices = %+v", d)
	}
	r = s.call("GET", "/fee-insights/trend?yearId="+year+"&classId="+class, acct, "")
	tr := decode[struct {
		Months []struct {
			Month               string
			Collected, Refunded int
		}
	}](t, r)
	if r.Code != http.StatusOK || len(tr.Months) != 1 || tr.Months[0].Month != "2026-04" || tr.Months[0].Collected != 610000 || tr.Months[0].Refunded != 20000 {
		t.Errorf("trend = %d %s", r.Code, r.Body)
	}
	for _, p := range []string{"/fee-insights/dashboard", "/fee-collection-register?scheduleId=" + schedule} {
		if r := s.call("GET", p, tina, ""); r.Code != http.StatusForbidden {
			t.Errorf("teacher %s = %d, want 403", p, r.Code)
		}
	}
}
