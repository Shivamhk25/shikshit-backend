package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestFeeElectionsAndPayments: only optional fee types can be elected, once per student, type and year; an active
// election makes the counter bill that optional fee, an inactive one does not. The payments list shows posted receipts
// newest first with filters, search and a total over every match; a receipt opens with its lines. The Principal reads
// but cannot elect; a Teacher is refused both.
func TestFeeElectionsAndPayments(t *testing.T) {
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
	ft := func(code, appl string) string {
		return mk(acct, "/fee-types", fmt.Sprintf(`{"code":%q,"name":%q,"categoryId":%q,"frequency":"once","applicability":%q}`, code, code+" fee", cat, appl))
	}
	tf, bus := ft("TF", "all"), ft("BUS", "optional")
	if r := s.call("PUT", "/fee-structures", acct, fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[{"feeTypeId":%q,"amount":250000},{"feeTypeId":%q,"amount":80000}]}`, year, class, tf, bus)); r.Code != http.StatusOK {
		t.Fatalf("structure = %d %s", r.Code, r.Body)
	}
	schedule := mk(acct, "/fee-schedules", fmt.Sprintf(`{"yearId":%q,"name":"Term 1","startDate":"2026-04-01","endDate":"2026-06-30","dueDate":"2026-04-10","feeTypeIds":[%q,%q]}`, year, tf, bus))

	// elections
	el := func(kid, fee, status string) string {
		return fmt.Sprintf(`{"studentId":%q,"feeTypeId":%q,"yearId":%q,"electedOn":"2026-04-02","status":%q}`, kid, fee, year, status)
	}
	ashaBus := mk(acct, "/student-fee-elections", el(asha, bus, "active"))
	for name, c := range map[string]struct {
		body, code string
	}{
		"a fee billed to all": {el(ravi, tf, "active"), "not_optional"},
		"the same again":      {el(asha, bus, "active"), "duplicate"},
		"unknown student":     {el("00000000-0000-4000-8000-000000000000", bus, "active"), "not_found"},
	} {
		r := s.call("POST", "/student-fee-elections", acct, c.body)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), c.code) {
			t.Errorf("election %s = %d %s, want 400 %s", name, r.Code, r.Body, c.code)
		}
	}
	raviBus := mk(acct, "/student-fee-elections", el(ravi, bus, "inactive"))
	if r := s.call("GET", "/student-fee-elections?feeTypeId="+bus+"&status=active", pria, ""); r.Code != http.StatusOK || decode[struct{ Items []idBody }](t, r).Items[0].ID != ashaBus {
		t.Errorf("principal lists active elections = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/student-fee-elections", pria, el(ravi, bus, "active")); r.Code != http.StatusForbidden {
		t.Errorf("principal elects = %d, want 403", r.Code)
	}
	if r := s.call("GET", "/student-fee-elections", tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher lists elections = %d, want 403", r.Code)
	}

	// only the active election bills the optional fee
	total := func(kid string) int {
		t.Helper()
		r := s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=2026-04-05", schedule, kid), acct, "")
		if r.Code != http.StatusOK {
			t.Fatalf("dues = %d %s", r.Code, r.Body)
		}
		return decode[struct{ TotalDue int }](t, r).TotalDue
	}
	if a, r := total(asha), total(ravi); a != 330000 || r != 250000 {
		t.Errorf("dues Asha %d (want 330000 with the bus), Ravi %d (want 250000, election inactive)", a, r)
	}
	if r := s.call("PUT", "/student-fee-elections/"+raviBus, acct, el(ravi, bus, "active")); r.Code != http.StatusOK {
		t.Fatalf("activate = %d %s", r.Code, r.Body)
	}
	if got := total(ravi); got != 330000 {
		t.Errorf("Ravi after opting in = %d, want 330000", got)
	}
	if r := s.call("DELETE", "/student-fee-elections/"+raviBus, acct, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", r.Code)
	}
	if got := total(ravi); got != 250000 {
		t.Errorf("Ravi after the election is deleted = %d, want 250000", got)
	}

	// payments
	pay := func(kid, key, method string, amount int, on string) string {
		t.Helper()
		b := fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":%q,"amount":%d,"paidOn":%q}`, kid, schedule, method, amount, on)
		r := s.postKeyed("/fee-collection/payments", acct, key, b)
		if r.Code != http.StatusCreated {
			t.Fatalf("pay = %d %s", r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	pay(asha, "key-asha-0001", "cash", 100000, "2026-04-03")
	pay(ravi, "key-ravi-0001", "upi", 50000, "2026-04-04")
	last := pay(asha, "key-asha-0002", "upi", 20000, "2026-04-05")
	type page struct {
		Items []struct {
			ID, Number, StudentName, Method string
			Amount                          int
		}
		Page        struct{ Total int }
		TotalAmount int
	}
	list := func(tok, query string) page {
		t.Helper()
		r := s.call("GET", "/payments"+query, tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("payments%s = %d %s", query, r.Code, r.Body)
		}
		return decode[page](t, r)
	}
	if p := list(acct, ""); p.Page.Total != 3 || p.TotalAmount != 170000 || p.Items[0].ID != last {
		t.Errorf("all payments = %+v, want 3 newest first totalling 170000", p)
	}
	if p := list(pria, "?method=upi"); p.Page.Total != 2 || p.TotalAmount != 70000 {
		t.Errorf("upi = %+v", p)
	}
	if p := list(acct, "?studentId="+asha+"&from=2026-04-04&to=2026-04-05"); p.Page.Total != 1 || p.Items[0].Amount != 20000 {
		t.Errorf("Asha 4th to 5th = %+v", p)
	}
	if p := list(acct, "?q=RCT-2026-000002"); p.Page.Total != 1 || p.Items[0].StudentName != "Ravi" {
		t.Errorf("search by receipt number = %+v", p)
	}
	if p := list(acct, "?sort=amount&pageSize=1"); len(p.Items) != 1 || p.Items[0].Amount != 20000 || p.TotalAmount != 170000 {
		t.Errorf("smallest first, one per page = %+v, want the total over every match", p)
	}
	if r := s.call("GET", "/payments?from=2026-04-05&to=2026-04-01", acct, ""); r.Code != http.StatusBadRequest {
		t.Errorf("to before from = %d, want 400", r.Code)
	}
	r := s.call("GET", "/payments/"+last, pria, "")
	if r.Code != http.StatusOK {
		t.Fatalf("payment = %d %s", r.Code, r.Body)
	}
	if got := decode[struct {
		Number string
		Lines  []struct{ Amount int }
	}](t, r); got.Number != "RCT-2026-000003" || len(got.Lines) == 0 {
		t.Errorf("payment detail = %+v", got)
	}
	if r := s.call("GET", "/payments", tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher lists payments = %d, want 403", r.Code)
	}

	// someone who sees payments but not the counter downloads the receipt PDF from the payment
	hash, _ := identity.HashPassword(password)
	var rid, uid string
	_ = s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'pview', 'pview') RETURNING id::text`, s.tenantID).Scan(&rid)
	_, _ = s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, 'fee.payments.view', 'tenant')`, s.tenantID, rid)
	_ = s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'pview', 'pview', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid)
	_, _ = s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid)
	pview := s.signIn(t, "pview").AccessToken
	if r := s.call("GET", "/payments/"+last+"/receipt.pdf", pview, ""); r.Code != http.StatusOK || !strings.HasPrefix(r.Body.String(), "%PDF") ||
		r.Header().Get("Content-Disposition") != `attachment; filename="receipt-RCT-2026-000003.pdf"` {
		t.Errorf("payments viewer PDF = %d %q", r.Code, r.Header().Get("Content-Disposition"))
	}
	if r := s.call("GET", "/fee-collection/receipts/"+last+"/receipt.pdf", pview, ""); r.Code != http.StatusForbidden {
		t.Errorf("payments viewer on the counter's PDF = %d, want 403", r.Code)
	}
	if r := s.call("GET", "/payments/"+last+"/receipt.pdf", tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher payment PDF = %d, want 403", r.Code)
	}
}
