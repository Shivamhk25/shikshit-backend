package apiv1_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	apiv1 "github.com/Shivamhk25/shikshit-backend/backend/internal/api/v1"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

func (s accessStack) postKeyed(path, token, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", apiv1.BasePath+path, strings.NewReader(body))
	req.Host = "demo.shikshit.test"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Client", "web")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	s.e.ServeHTTP(rec, req)
	return rec
}

// TestFeeCollectionDuesAndPosting walks a counter: dues are the class amounts of the schedule's fee types (only the
// ones that apply to the student), less concessions on the due date, plus a capped late fee after the grace days; a
// payment pays the late fee first, then the heads; it is numbered per year; repeating the key returns the same receipt;
// more than is due is refused; two counters at once cannot both take the last due; receipts cannot be edited; only
// school-wide holders of fee.fee_collection reach it. Student concessions validate their value and take the type's default.
func TestFeeCollectionDuesAndPosting(t *testing.T) {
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
	mapping := mk(boss, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, sec))
	enrol := func(code, name, admitted string) string {
		kid := mk(boss, "/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01","admissionDate":%q}`, code, name, admitted))
		mk(boss, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q,"rollNumber":%q}`, kid, year, class, sec, code))
		return kid
	}
	asha, ravi := enrol("1", "Asha", "2026-04-05"), enrol("2", "Ravi", "2020-01-10")
	cat := mk(acct, "/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	ft := func(code, appl string) string {
		return mk(acct, "/fee-types", fmt.Sprintf(`{"code":%q,"name":%q,"categoryId":%q,"frequency":"once","applicability":%q}`, code, code+" fee", cat, appl))
	}
	tf, adm, opt := ft("TF", "all"), ft("ADM", "new_students"), ft("OPT", "optional")
	if r := s.call("PUT", "/fee-structures", acct, fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[{"feeTypeId":%q,"amount":250000},{"feeTypeId":%q,"amount":500000},{"feeTypeId":%q,"amount":9900}]}`, year, class, tf, adm, opt)); r.Code != http.StatusOK {
		t.Fatalf("structure = %d %s", r.Code, r.Body)
	}
	schedule := mk(acct, "/fee-schedules", fmt.Sprintf(`{"yearId":%q,"name":"Term 1","startDate":"2026-04-01","endDate":"2026-06-30","dueDate":"2026-04-10","feeTypeIds":[%q,%q,%q]}`, year, tf, adm, opt))
	mk(acct, "/late-fee-rules", fmt.Sprintf(`{"code":"LF","daysAfterDue":10,"valueType":"percentage","value":200,"maxCap":3000,"feeTypeIds":[%q]}`, tf))
	staff := mk(acct, "/concession-types", `{"code":"STF","name":"Staff ward","valueType":"percentage","defaultValue":1000}`)

	// student concessions
	conc := func(kid, ctype, value, from, until string) string {
		return fmt.Sprintf(`{"studentId":%q,"concessionTypeId":%q,"value":%s,"effectiveFrom":%q,"effectiveUntil":%s,"feeTypeIds":[%q]}`, kid, ctype, value, from, until, tf)
	}
	rec := s.call("POST", "/student-concessions", acct, conc(asha, staff, "null", "2026-04-01", "null"))
	if rec.Code != http.StatusCreated || decode[struct{ Value int }](t, rec).Value != 1000 {
		t.Fatalf("concession with the default value = %d %s", rec.Code, rec.Body)
	}
	for name, b := range map[string]string{
		"over 100%":         conc(asha, staff, "10001", "2026-04-01", "null"),
		"until before from": conc(asha, staff, "500", "2026-04-01", `"2026-03-01"`),
		"unknown student":   conc("00000000-0000-4000-8000-000000000000", staff, "500", "2026-04-01", "null"),
	} {
		if r := s.call("POST", "/student-concessions", acct, b); r.Code != http.StatusBadRequest {
			t.Errorf("concession %s = %d %s", name, r.Code, r.Body)
		}
	}
	// a concession that ended before the due date does not count
	mk(acct, "/student-concessions", conc(ravi, staff, "5000", "2026-01-01", `"2026-03-31"`))

	type line struct {
		Code                              string
		Gross, Concession, Net, Paid, Due int
	}
	type dues struct {
		Lines    []line
		LateFees []struct{ Amount, Paid, Due int }
		TotalDue int
	}
	duesOf := func(kid, on string) dues {
		t.Helper()
		r := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=%s", schedule, kid, on), acct, "")
		if r.Code != http.StatusOK {
			t.Fatalf("dues = %d %s", r.Code, r.Body)
		}
		return decode[dues](t, r)
	}
	// Asha is new: tuition 2500 less 10% = 2250, admission 5000; optional fees are not billed; no late fee yet
	d := duesOf(asha, "2026-04-15")
	if d.TotalDue != 725000 || len(d.Lines) != 2 || d.Lines[1].Code != "TF" || d.Lines[1].Concession != 25000 || len(d.LateFees) != 0 {
		t.Errorf("Asha = %+v", d)
	}
	// Ravi is not new (no admission fee), his concession ended; on the 25th the 2% late fee (5000) is capped at 3000
	d = duesOf(ravi, "2026-04-25")
	if d.TotalDue != 253000 || len(d.Lines) != 1 || d.Lines[0].Concession != 0 || len(d.LateFees) != 1 || d.LateFees[0].Amount != 3000 {
		t.Errorf("Ravi late = %+v", d)
	}
	if d := duesOf(ravi, "2026-04-20"); d.TotalDue != 250000 {
		t.Errorf("Ravi on the last grace day = %+v", d)
	}

	pay := func(kid, method, ref string, amount int, on string) string {
		return fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":%q,"reference":%s,"amount":%d,"paidOn":%q}`, kid, schedule, method, ref, amount, on)
	}
	type receipt struct {
		ID, Number string
		Amount     int
		Lines      []struct {
			Kind   string
			Amount int
		}
	}
	rec = s.postKeyed("/fee-collection/payments", acct, "key-ravi-0001", pay(ravi, "cash", "null", 100000, "2026-04-25"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("partial payment = %d %s", rec.Code, rec.Body)
	}
	first := decode[receipt](t, rec)
	if first.Number != "RCT-2026-000001" || len(first.Lines) != 2 || first.Lines[0].Kind != "late_fee" || first.Lines[0].Amount != 3000 || first.Lines[1].Amount != 97000 {
		t.Errorf("receipt = %+v, want the late fee paid first", first)
	}
	rec = s.postKeyed("/fee-collection/payments", acct, "key-ravi-0001", pay(ravi, "cash", "null", 100000, "2026-04-25"))
	if rec.Code != http.StatusOK || decode[receipt](t, rec).ID != first.ID {
		t.Errorf("same key again = %d %s, want 200 with the first receipt", rec.Code, rec.Body)
	}
	if r := s.postKeyed("/fee-collection/payments", acct, "key-ravi-0001", pay(ravi, "cash", "null", 100, "2026-04-25")); r.Code != http.StatusConflict {
		t.Errorf("same key, other payment = %d, want 409", r.Code)
	}
	if d := duesOf(ravi, "2026-04-25"); d.TotalDue != 153000 || d.LateFees[0].Due != 0 {
		t.Errorf("Ravi after paying = %+v", d)
	}
	for name, r := range map[string]*httptest.ResponseRecorder{
		"more than due":     s.postKeyed("/fee-collection/payments", acct, "key-ravi-0002", pay(ravi, "cash", "null", 153001, "2026-04-25")),
		"cheque without no": s.postKeyed("/fee-collection/payments", acct, "key-ravi-0003", pay(ravi, "cheque", "null", 100, "2026-04-25")),
		"in the future":     s.postKeyed("/fee-collection/payments", acct, "key-ravi-0004", pay(ravi, "cash", "null", 100, "2999-01-01")),
		"no key":            s.postKeyed("/fee-collection/payments", acct, "", pay(ravi, "cash", "null", 100, "2026-04-25")),
		"short key":         s.postKeyed("/fee-collection/payments", acct, "k1", pay(ravi, "cash", "null", 100, "2026-04-25")),
	} {
		if r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	// a post waits while another transaction holds the student (two counters take turns). The test lock does not
	// block the foreign-key checks, so only the posting's own lock on the student makes it wait.
	lock, err := s.adm.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(bg, `SELECT 1 FROM students WHERE id = $1 FOR NO KEY UPDATE`, ravi); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- s.postKeyed("/fee-collection/payments", acct, "key-wait-0001", pay(ravi, "cash", "null", 1000, "2026-04-25")).Code
	}()
	select {
	case c := <-done:
		t.Errorf("post finished (%d) while the student was locked by another transaction", c)
	case <-time.After(400 * time.Millisecond):
	}
	_ = lock.Rollback(bg)
	if c := <-done; c != http.StatusCreated {
		t.Errorf("post after the lock = %d", c)
	}
	// two counters at once for the rest of Ravi's due: one wins, the other is refused
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = s.postKeyed("/fee-collection/payments", acct, fmt.Sprintf("key-race-%04d", i), pay(ravi, "upi", `"UPI123"`, 152000, "2026-04-25")).Code
		}(i)
	}
	wg.Wait()
	if !(codes[0] == http.StatusCreated && codes[1] == http.StatusBadRequest || codes[1] == http.StatusCreated && codes[0] == http.StatusBadRequest) {
		t.Errorf("concurrent posts = %v, want one 201 and one 400", codes)
	}
	if d := duesOf(ravi, "2026-04-25"); d.TotalDue != 0 {
		t.Errorf("Ravi after the race = %+v", d)
	}
	rec = s.postKeyed("/fee-collection/payments", acct, "key-asha-0001", pay(asha, "cheque", `"CHQ-77"`, 725000, "2026-04-15"))
	if rec.Code != http.StatusCreated || decode[receipt](t, rec).Number != "RCT-2026-000004" {
		t.Errorf("Asha pays all = %d %s", rec.Code, rec.Body)
	}
	if r := s.postKeyed("/fee-collection/payments", acct, "key-asha-0002", pay(asha, "cash", "null", 100, "2026-04-15")); r.Code != http.StatusBadRequest {
		t.Errorf("nothing due = %d", r.Code)
	}
	r := s.call("GET", fmt.Sprintf("/fee-collection/roster?scheduleId=%s&classId=%s&sectionId=%s&paidOn=2026-04-25", schedule, class, sec), pria, "")
	roster := decode[struct {
		Items []struct {
			Name           string
			TotalDue, Paid int
		}
	}](t, r)
	if r.Code != http.StatusOK || len(roster.Items) != 2 || roster.Items[0].Paid != 725000 || roster.Items[1].Paid != 253000 || roster.Items[1].TotalDue != 0 {
		t.Errorf("roster = %d %+v", r.Code, roster)
	}
	// receipts: readable, a PDF, and append-only
	if r := s.call("GET", "/fee-collection/receipts/"+first.ID, pria, ""); r.Code != http.StatusOK {
		t.Errorf("principal reads a receipt = %d", r.Code)
	}
	if r := s.call("GET", "/fee-collection/receipts/"+first.ID+"/receipt.pdf", acct, ""); r.Code != http.StatusOK || !strings.HasPrefix(r.Body.String(), "%PDF") {
		t.Errorf("receipt PDF = %d", r.Code)
	}
	if _, err := s.adm.Exec(bg, `UPDATE fee_receipts SET amount = 1 WHERE id = $1`, first.ID); err == nil {
		t.Errorf("a receipt could be edited")
	}
	// who may: the Principal reads but cannot post; a Teacher is refused; a class-section grant is refused
	if r := s.postKeyed("/fee-collection/payments", pria, "key-pria-0001", pay(ravi, "cash", "null", 1, "2026-04-25")); r.Code != http.StatusForbidden {
		t.Errorf("principal posts = %d, want 403", r.Code)
	}
	if r := s.call("GET", "/student-concessions", tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher concessions = %d", r.Code)
	}
	hash, _ := identity.HashPassword(password)
	var rid, uid string
	_ = s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'fcs', 'fcs') RETURNING id::text`, s.tenantID).Scan(&rid)
	_, _ = s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, 'fee.fee_collection.view', 'class_section'), ($1, $2, 'fee.fee_collection.create', 'class_section')`, s.tenantID, rid)
	_ = s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'fcs', 'fcs', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid)
	_, _ = s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid)
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, uid, mapping)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	sectionOnly := s.signIn(t, "fcs").AccessToken
	if r := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s", schedule, ravi), sectionOnly, ""); r.Code != http.StatusForbidden {
		t.Errorf("class-section grant reads dues = %d, want 403", r.Code)
	}
	var audited int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'fee_receipts.create'`).Scan(&audited)
	if audited != 4 {
		t.Errorf("receipt audit rows = %d, want 4 (the replay adds none)", audited)
	}
}
