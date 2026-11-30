package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestFeeRefunds: a refund gives back money on refundable fees only, at most what the payment paid less earlier refunds,
// and the fee stays settled; a cancellation voids the whole payment so its fees are owed again, once, and not after a
// refund; refunds are numbered, idempotent and need a reason; the payments list shows the status and what was kept.
// Every refund and cancellation waits for a second Accountant's approval: a requested one changes no money but holds
// its amount back, the requester and the Principal cannot approve it, and a rejected one frees the amount again.
// The Principal reads refunds but cannot give one; a Teacher is refused.
func TestFeeRefunds(t *testing.T) {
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
	year := mk(boss, "/academic-years", `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	class := mk(boss, "/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	sec := mk(boss, "/sections", `{"code":"A","name":"A"}`)
	mk(boss, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, sec))
	enrol := func(code, name string) string {
		kid := mk(boss, "/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01","admissionDate":"2020-01-10"}`, code, name))
		mk(boss, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q,"rollNumber":%q}`, kid, year, class, sec, code))
		return kid
	}
	asha, ravi := enrol("1", "Asha"), enrol("2", "Ravi")
	cat := mk(acct, "/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	ft := func(code string, refundable bool) string {
		return mk(acct, "/fee-types", fmt.Sprintf(`{"code":%q,"name":%q,"categoryId":%q,"frequency":"once","applicability":"all","isRefundable":%t}`, code, code+" fee", cat, refundable))
	}
	tf, dep := ft("TF", false), ft("DEP", true)
	if r := s.call("PUT", "/fee-structures", acct, fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[{"feeTypeId":%q,"amount":250000},{"feeTypeId":%q,"amount":100000}]}`, year, class, tf, dep)); r.Code != http.StatusOK {
		t.Fatalf("structure = %d %s", r.Code, r.Body)
	}
	schedule := mk(acct, "/fee-schedules", fmt.Sprintf(`{"yearId":%q,"name":"Term 1","startDate":"2026-04-01","endDate":"2026-06-30","dueDate":"2026-04-10","feeTypeIds":[%q,%q]}`, year, tf, dep))
	pay := func(kid, key string, amount int) string {
		t.Helper()
		r := s.postKeyed("/fee-collection/payments", acct, key, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":"cash","amount":%d,"paidOn":"2026-04-05"}`, kid, schedule, amount))
		if r.Code != http.StatusCreated {
			t.Fatalf("pay = %d %s", r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	due := func(kid string) int {
		t.Helper()
		r := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=2026-04-06", schedule, kid), acct, "")
		if r.Code != http.StatusOK {
			t.Fatalf("dues = %d %s", r.Code, r.Body)
		}
		return decode[struct{ TotalDue int }](t, r).TotalDue
	}
	full := pay(asha, "key-asha-0001", 350000)
	part := pay(ravi, "key-ravi-0001", 100000)

	// what can be given back on Asha's payment: only the deposit
	r := s.call("GET", "/payments/"+full+"/refund-options", acct, "")
	opts := decode[struct {
		Cancellable bool
		Lines       []struct {
			FeeTypeID  string `json:"feeTypeId"`
			Refundable int
		}
	}](t, r)
	if r.Code != http.StatusOK || !opts.Cancellable || len(opts.Lines) != 2 {
		t.Fatalf("options = %d %s", r.Code, r.Body)
	}
	for _, l := range opts.Lines {
		if want := map[string]int{dep: 100000, tf: 0}[l.FeeTypeID]; l.Refundable != want {
			t.Errorf("refundable %s = %d, want %d", l.FeeTypeID, l.Refundable, want)
		}
	}

	refund := func(receipt, kind, method, ref, on, lines string) string {
		return fmt.Sprintf(`{"receiptId":%q,"kind":%q,"method":%q,"reference":%s,"refundedOn":%q,"reason":"Left school","lines":%s}`, receipt, kind, method, ref, on, lines)
	}
	line := func(fee string, amount int) string { return fmt.Sprintf(`[{"feeTypeId":%q,"amount":%d}]`, fee, amount) }
	for name, c := range map[string]struct{ body, code string }{
		"a fee that is not refundable": {refund(full, "refund", "cash", "null", "2026-04-20", line(tf, 1000)), "not_refundable"},
		"more than was paid":           {refund(full, "refund", "cash", "null", "2026-04-20", line(dep, 100001)), "more_than_paid"},
		"before the payment":           {refund(full, "refund", "cash", "null", "2026-04-01", line(dep, 1000)), "before_payment"},
		"a cheque with no number":      {refund(full, "refund", "cheque", "null", "2026-04-20", line(dep, 1000)), "required"},
		"a refund with no lines":       {refund(full, "refund", "cash", "null", "2026-04-20", "[]"), "required"},
		"a cancellation with lines":    {refund(full, "cancellation", "cash", "null", "2026-04-20", line(dep, 1000)), "not_allowed"},
	} {
		rec := s.postKeyed("/payment-refunds", acct, "key-bad-"+strings.ReplaceAll(name, " ", "-"), c.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("refund %s = %d %s, want 400 %s", name, rec.Code, rec.Body, c.code)
		}
	}
	if rec := s.postKeyed("/payment-refunds", acct, "", refund(full, "refund", "cash", "null", "2026-04-20", line(dep, 1000))); rec.Code != http.StatusBadRequest {
		t.Errorf("no key = %d, want 400", rec.Code)
	}

	// a partial deposit refund, replayed safely
	body := refund(full, "refund", "bank_transfer", `"NEFT-1"`, "2026-04-20", line(dep, 40000))
	rec := s.postKeyed("/payment-refunds", acct, "key-refund-0001", body)
	type refundBody struct {
		ID, Number, Status string
		Amount             int
	}
	first := decode[refundBody](t, rec)
	if rec.Code != http.StatusCreated || first.Number != "RFD-2026-000001" || first.Amount != 40000 || first.Status != "requested" {
		t.Fatalf("refund = %d %s", rec.Code, rec.Body)
	}
	if rec := s.postKeyed("/payment-refunds", acct, "key-refund-0001", body); rec.Code != http.StatusOK || decode[refundBody](t, rec).ID != first.ID {
		t.Errorf("same key again = %d %s, want 200 with the first refund", rec.Code, rec.Body)
	}
	if rec := s.postKeyed("/payment-refunds", acct, "key-refund-0001", refund(full, "refund", "cash", "null", "2026-04-20", line(dep, 1))); rec.Code != http.StatusConflict {
		t.Errorf("same key, other refund = %d, want 409", rec.Code)
	}
	if rec := s.postKeyed("/payment-refunds", acct, "key-refund-0002", refund(full, "refund", "cash", "null", "2026-04-20", line(dep, 60001))); rec.Code != http.StatusBadRequest {
		t.Errorf("more than is left after the first refund = %d, want 400", rec.Code)
	}
	if got := due(asha); got != 0 {
		t.Errorf("Asha's dues after a refund = %d, want 0 (the deposit stays settled)", got)
	}
	// waiting for approval: no money has moved yet; neither the requester nor the Principal may approve it
	kept := func() int {
		t.Helper()
		r := s.call("GET", "/payments", acct, "")
		return decode[struct{ TotalAmount int }](t, r).TotalAmount
	}
	if got := kept(); got != 450000 {
		t.Errorf("payments kept before approval = %d, want 450000", got)
	}
	for who, tok := range map[string]string{"the requester": acct, "the principal": pria} {
		if code := s.decide(t, tok, first.ID, "approve"); code == http.StatusOK {
			t.Errorf("%s approved the refund", who)
		}
	}
	s.approveAll(t, first.ID)
	if got := kept(); got != 410000 {
		t.Errorf("payments kept after approval = %d, want 410000", got)
	}
	if rec := s.postKeyed("/payment-refunds", acct, "key-cancel-asha", refund(full, "cancellation", "cash", "null", "2026-04-20", "null")); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "has_refunds") {
		t.Errorf("cancel after a refund = %d %s, want 400 has_refunds", rec.Code, rec.Body)
	}

	// cancelling Ravi's payment makes it owed again, once
	if got := due(ravi); got != 250000 {
		t.Fatalf("Ravi before = %d", got)
	}
	rec = s.postKeyed("/payment-refunds", acct, "key-cancel-ravi", refund(part, "cancellation", "cash", "null", "2026-04-21", "null"))
	cancel := decode[refundBody](t, rec)
	if rec.Code != http.StatusCreated || cancel.Amount != 100000 {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body)
	}
	if got := due(ravi); got != 250000 {
		t.Errorf("Ravi while the cancellation waits = %d, want 250000 (nothing owed again yet)", got)
	}
	if got := kept(); got != 410000 {
		t.Errorf("payments kept while the cancellation waits = %d, want 410000", got)
	}
	if code := s.decide(t, s.sectionApprover(t, "fee.payment_refunds.edit"), cancel.ID, "approve"); code == http.StatusOK {
		t.Error("a class-section grant approved a refund")
	}
	s.approveAll(t, cancel.ID)
	if got := kept(); got != 310000 {
		t.Errorf("payments kept after the cancellation = %d, want 310000", got)
	}
	if got := due(ravi); got != 350000 {
		t.Errorf("Ravi after the cancellation = %d, want 350000", got)
	}
	for name, b := range map[string]string{
		"cancel again":            refund(part, "cancellation", "cash", "null", "2026-04-21", "null"),
		"refund after cancelling": refund(part, "refund", "cash", "null", "2026-04-21", line(dep, 1000)),
	} {
		if rec := s.postKeyed("/payment-refunds", acct, "key-"+strings.ReplaceAll(name, " ", "-"), b); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "cancelled") {
			t.Errorf("%s = %d %s, want 400 cancelled", name, rec.Code, rec.Body)
		}
	}

	// lists
	type page struct {
		Items []struct {
			ID, Status, Kind string
			Refunded         int
		}
		Page        struct{ Total int }
		TotalAmount int
	}
	list := func(tok, path string) page {
		t.Helper()
		r := s.call("GET", path, tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, r.Code, r.Body)
		}
		return decode[page](t, r)
	}
	if p := list(pria, "/payment-refunds"); p.Page.Total != 2 || p.TotalAmount != 140000 || p.Items[0].Kind != "cancellation" || p.Items[0].Status != "approved" {
		t.Errorf("refunds = %+v", p)
	}
	if p := list(acct, "/payment-refunds?kind=refund&q=RFD-2026-000001"); p.Page.Total != 1 || p.Items[0].ID != first.ID {
		t.Errorf("refunds by kind and number = %+v", p)
	}
	p := list(acct, "/payments")
	if p.TotalAmount != 310000 {
		t.Errorf("payments kept = %d, want 310000 (350000 less 40000 refunded; the cancelled one counts nothing)", p.TotalAmount)
	}
	for _, it := range p.Items {
		if want := map[string]string{full: "paid", part: "cancelled"}[it.ID]; it.Status != want || (it.ID == full && it.Refunded != 40000) {
			t.Errorf("payment %s = %+v", it.ID, it)
		}
	}
	if r := s.call("GET", "/payment-refunds/"+first.ID, pria, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "DEP fee") {
		t.Errorf("refund detail = %d %s", r.Code, r.Body)
	}

	// who may
	if rec := s.postKeyed("/payment-refunds", pria, "key-pria-0001", refund(full, "refund", "cash", "null", "2026-04-20", line(dep, 1))); rec.Code != http.StatusForbidden {
		t.Errorf("principal refunds = %d, want 403", rec.Code)
	}
	if r := s.call("GET", "/payment-refunds", tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher lists refunds = %d, want 403", r.Code)
	}
	var audited int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'fee_refunds.create'`).Scan(&audited)
	if audited != 2 {
		t.Errorf("refund audit rows = %d, want 2 (the replay adds none)", audited)
	}
	var changed int
	if _, err := s.adm.Exec(bg, `UPDATE fee_refunds SET amount = 1`); err == nil {
		changed = 1
	}
	if changed != 0 {
		t.Error("a refund could be changed")
	}

	// a cancelled late payment: the late fee it paid is owed again, along with the fees
	mk(acct, "/late-fee-rules", fmt.Sprintf(`{"code":"LF","daysAfterDue":10,"valueType":"fixed","value":5000,"feeTypeIds":[%q]}`, tf))
	meera := enrol("3", "Meera")
	type lateDues struct {
		TotalDue int
		LateFees []struct{ Amount, Paid, Due int }
	}
	duesOn := func(kid, on string) lateDues {
		t.Helper()
		r := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=%s", schedule, kid, on), acct, "")
		if r.Code != http.StatusOK {
			t.Fatalf("dues = %d %s", r.Code, r.Body)
		}
		return decode[lateDues](t, r)
	}
	if d := duesOn(meera, "2026-04-25"); d.TotalDue != 355000 || len(d.LateFees) != 1 || d.LateFees[0].Due != 5000 {
		t.Fatalf("Meera before = %+v, want 350000 plus a 5000 late fee", d)
	}
	r = s.postKeyed("/fee-collection/payments", acct, "key-meera-0001", fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":"cash","amount":355000,"paidOn":"2026-04-25"}`, meera, schedule))
	if r.Code != http.StatusCreated {
		t.Fatalf("late payment = %d %s", r.Code, r.Body)
	}
	latePaid := decode[idBody](t, r).ID
	if d := duesOn(meera, "2026-04-26"); d.TotalDue != 0 || len(d.LateFees) != 1 || d.LateFees[0].Paid != 5000 {
		t.Fatalf("Meera after paying = %+v", d)
	}
	rec = s.postKeyed("/payment-refunds", acct, "key-cancel-meera", refund(latePaid, "cancellation", "cash", "null", "2026-04-26", "null"))
	if rec.Code != http.StatusCreated || decode[refundBody](t, rec).Amount != 355000 {
		t.Fatalf("cancel the late payment = %d %s, want 355000 voided", rec.Code, rec.Body)
	}
	s.approveAll(t, decode[refundBody](t, rec).ID)
	if d := duesOn(meera, "2026-04-26"); d.TotalDue != 355000 || len(d.LateFees) != 1 || d.LateFees[0].Paid != 0 || d.LateFees[0].Due != 5000 {
		t.Errorf("Meera after the cancellation = %+v, want the fees and the late fee owed again", d)
	}

	// a rejected request frees what it held back: 60000 of the deposit is left, 50000 is asked and rejected, then
	// 60000 can be asked again
	rec = s.postKeyed("/payment-refunds", acct, "key-refund-0003", refund(full, "refund", "cash", "null", "2026-04-22", line(dep, 50000)))
	held := decode[refundBody](t, rec)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second refund = %d %s", rec.Code, rec.Body)
	}
	if r := s.postKeyed("/payment-refunds", acct, "key-refund-0004", refund(full, "refund", "cash", "null", "2026-04-22", line(dep, 10001))); r.Code != http.StatusBadRequest {
		t.Errorf("more than is left while one waits = %d, want 400", r.Code)
	}
	if code := s.decide(t, s.secondAccountant(t), held.ID, "reject"); code != http.StatusOK {
		t.Fatalf("reject = %d", code)
	}
	if r := s.call("GET", "/payment-refunds/"+held.ID, acct, ""); decode[refundBody](t, r).Status != "rejected" {
		t.Errorf("rejected refund = %s", r.Body)
	}
	if r := s.postKeyed("/payment-refunds", acct, "key-refund-0005", refund(full, "refund", "cash", "null", "2026-04-22", line(dep, 60000))); r.Code != http.StatusCreated {
		t.Errorf("the freed amount = %d %s, want 201", r.Code, r.Body)
	}
	if p := list(acct, "/payment-refunds?status=rejected"); p.Page.Total != 1 || p.TotalAmount != 0 {
		t.Errorf("rejected list = %+v, want one, counting no money", p)
	}
}
