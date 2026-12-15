package apiv1_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// feeOnlineFixture is a school with one schedule (tuition ₹2,500 for Class 5), two enrolled students and a parent
// account linked to Asha only, holding the Parent role.
type feeOnlineFixture struct {
	s                              accessStack
	boss, acct, pria, tina, parent string
	year, class, schedule, tf      string
	asha, ravi                     string
	parentID                       string
}

func newFeeOnlineFixture(t *testing.T) feeOnlineFixture {
	t.Helper()
	s := newAccessStack(t)
	f := feeOnlineFixture{s: s, boss: s.signIn(t, "boss").AccessToken, acct: s.signIn(t, "acct").AccessToken, pria: s.signIn(t, "pria").AccessToken, tina: s.signIn(t, "tina").AccessToken}
	mk := func(tok, path, b string) string {
		t.Helper()
		rec := s.call("POST", path, tok, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	f.year = mk(f.boss, "/academic-years", `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31","isCurrent":true}`)
	f.class = mk(f.boss, "/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	sec := mk(f.boss, "/sections", `{"code":"A","name":"A"}`)
	mk(f.boss, "/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, f.year, f.class, sec))
	enrol := func(code, name string) string {
		kid := mk(f.boss, "/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01","admissionDate":"2020-01-10"}`, code, name))
		mk(f.boss, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q,"rollNumber":%q}`, kid, f.year, f.class, sec, code))
		return kid
	}
	f.asha, f.ravi = enrol("1", "Asha"), enrol("2", "Ravi")
	cat := mk(f.acct, "/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	f.tf = mk(f.acct, "/fee-types", fmt.Sprintf(`{"code":"TF","name":"Tuition fee","categoryId":%q,"frequency":"once","applicability":"all"}`, cat))
	if r := s.call("PUT", "/fee-structures", f.acct, fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[{"feeTypeId":%q,"amount":250000}]}`, f.year, f.class, f.tf)); r.Code != http.StatusOK {
		t.Fatalf("structure = %d %s", r.Code, r.Body)
	}
	f.schedule = mk(f.acct, "/fee-schedules", fmt.Sprintf(`{"yearId":%q,"name":"Term 1","startDate":"2026-04-01","endDate":"2026-06-30","dueDate":"2026-04-10","feeTypeIds":[%q]}`, f.year, f.tf))
	// a parent account linked to Asha's guardian
	hash, _ := identity.HashPassword(password)
	var gid string
	_ = s.adm.QueryRow(bg, `INSERT INTO guardians (tenant_id, name, phone) VALUES ($1, 'Sunil', '9876543210') RETURNING id::text`, s.tenantID).Scan(&gid)
	if _, err := s.adm.Exec(bg, `INSERT INTO student_guardians (tenant_id, student_id, guardian_id, relation) VALUES ($1, $2::uuid, $3::uuid, 'father')`, s.tenantID, f.asha, gid); err != nil {
		t.Fatal(err)
	}
	var uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id) VALUES ($1, 'sunil', 'Sunil', 'active', $2, 'guardian', $3::uuid) RETURNING id::text`, s.tenantID, hash, gid).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	// the Parent role, as POST /parent-links gives it (founder A-35): the /me/fee-* operations need slf.fee_dues.*
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id, reason) SELECT $1, $2::uuid, id, 'parent_link' FROM roles WHERE tenant_id = $1 AND code = 'parent'`, s.tenantID, uid); err != nil {
		t.Fatal(err)
	}
	f.parentID = uid
	f.parent = s.signIn(t, "sunil").AccessToken
	return f
}

func (f feeOnlineFixture) due(t *testing.T, kid string) int {
	t.Helper()
	r := f.s.call("GET", fmt.Sprintf("/fee-collection/dues?scheduleId=%s&studentId=%s&paidOn=2026-04-08", f.schedule, kid), f.acct, "")
	if r.Code != http.StatusOK {
		t.Fatalf("dues = %d %s", r.Code, r.Body)
	}
	return decode[struct{ TotalDue int }](t, r).TotalDue
}

func wantCode(t *testing.T, name string, rec interface {
	Result() *http.Response
}, body string, status int, code string) {
	t.Helper()
	if got := rec.Result().StatusCode; got != status || (code != "" && !strings.Contains(body, code)) {
		t.Errorf("%s = %d %s, want %d %s", name, got, body, status, code)
	}
}

// TestTransportFees: rates validate their dates and code; the Principal reads, a Teacher is refused.
func TestTransportFees(t *testing.T) {
	f := newFeeOnlineFixture(t)
	body := func(code, charge, until string) string {
		return fmt.Sprintf(`{"code":%q,"chargeType":%q,"transportType":"bus","amount":150000,"billingFrequency":"monthly","appliesTo":"all","effectiveFrom":"2026-04-01","effectiveUntil":%s}`, code, charge, until)
	}
	r := f.s.call("POST", "/transport-fees", f.acct, body("BUS-A", "fixed", "null"))
	if r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"currency":"INR"`) {
		t.Fatalf("create = %d %s", r.Code, r.Body)
	}
	r = f.s.call("POST", "/transport-fees", f.acct, body("bus-a", "per_km", "null"))
	wantCode(t, "duplicate code", r, r.Body.String(), http.StatusBadRequest, "duplicate")
	r = f.s.call("POST", "/transport-fees", f.acct, body("VAN", "per_km", `"2026-03-01"`))
	wantCode(t, "until before from", r, r.Body.String(), http.StatusBadRequest, "before_start")
	r = f.s.call("POST", "/transport-fees", f.acct, strings.Replace(body("VAN", "per_km", "null"), `"amount":150000`, `"amount":0`, 1))
	wantCode(t, "zero amount", r, r.Body.String(), http.StatusBadRequest, "")
	if r := f.s.call("GET", "/transport-fees?chargeType=fixed", f.pria, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "BUS-A") {
		t.Errorf("principal list = %d %s", r.Code, r.Body)
	}
	if r := f.s.call("POST", "/transport-fees", f.pria, body("X", "fixed", "null")); r.Code != http.StatusForbidden {
		t.Errorf("principal create = %d, want 403", r.Code)
	}
	if r := f.s.call("GET", "/transport-fees", f.tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher = %d, want 403", r.Code)
	}
	// applies to: a route or stop needs its name; chosen students need codes of the school's students
	group := func(code, appliesTo, extra string) string {
		return fmt.Sprintf(`{"code":%q,"chargeType":"fixed","transportType":"van","amount":90000,"billingFrequency":"monthly","appliesTo":%q,"effectiveFrom":"2026-04-01"%s}`, code, appliesTo, extra)
	}
	type rate struct {
		ID, AppliesTo              string
		AppliesToRef, StudentCodes *string
	}
	// (the school has the transport module: a route rate names a route by id, see TestTransportFeeRatesNameARealRouteOrStop)
	r = f.s.call("POST", "/transport-fees", f.acct, group("R1", "route", ""))
	wantCode(t, "route without a route", r, r.Body.String(), http.StatusBadRequest, "routeId")
	var north string
	if err := f.s.adm.QueryRow(bg, `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes)
		VALUES ($1, 'N1', 'North loop', 'both', 'a', 'b', 1000, 10) RETURNING id::text`, f.s.tenantID).Scan(&north); err != nil {
		t.Fatal(err)
	}
	r = f.s.call("POST", "/transport-fees", f.acct, group("R1", "route", `,"routeId":"`+north+`","studentCodes":"1"`))
	if x := decode[rate](t, r); r.Code != http.StatusCreated || x.AppliesToRef == nil || *x.AppliesToRef != "North loop" || x.StudentCodes != nil {
		t.Errorf("route = %d %s", r.Code, r.Body)
	}
	r = f.s.call("POST", "/transport-fees", f.acct, group("C1", "chosen_students", ""))
	wantCode(t, "chosen without codes", r, r.Body.String(), http.StatusBadRequest, "studentCodes")
	r = f.s.call("POST", "/transport-fees", f.acct, group("C1", "chosen_students", `,"studentCodes":"2, NOPE"`))
	wantCode(t, "an unknown code", r, r.Body.String(), http.StatusBadRequest, "NOPE")
	r = f.s.call("POST", "/transport-fees", f.acct, group("C1", "chosen_students", `,"studentCodes":"2\n1, 2","appliesToRef":"ignored"`))
	chosen := decode[rate](t, r)
	if r.Code != http.StatusCreated || chosen.StudentCodes == nil || *chosen.StudentCodes != "1, 2" || chosen.AppliesToRef != nil {
		t.Fatalf("chosen students = %d %s", r.Code, r.Body)
	}
	r = f.s.call("PUT", "/transport-fees/"+chosen.ID, f.acct, group("C1", "transport_users", `,"studentCodes":"1"`))
	if x := decode[rate](t, r); r.Code != http.StatusOK || x.AppliesTo != "transport_users" || x.StudentCodes != nil {
		t.Errorf("to transport users = %d %s, want the chosen students cleared", r.Code, r.Body)
	}
	var linked int
	_ = f.s.adm.QueryRow(bg, `SELECT count(*) FROM transport_fee_rate_students`).Scan(&linked)
	if linked != 0 {
		t.Errorf("links left = %d, want 0", linked)
	}
}

// TestRegistrationPayments: one paid fee per registration, numbered and idempotent; cancelling with a reason frees it;
// a closed registration takes no fee; a payment row cannot be edited.
func TestRegistrationPayments(t *testing.T) {
	f := newFeeOnlineFixture(t)
	s := f.s
	newReg := func(app, status string) string {
		var id string
		if err := s.adm.QueryRow(bg, `INSERT INTO student_registrations (tenant_id, application_number, applied_on, first_name, date_of_birth, guardian_phone, class_id, year_id, status)
			VALUES ($1, $2, '2026-03-01', 'Meera', '2020-01-01', '9876543210', $3::uuid, $4::uuid, $5) RETURNING id::text`, s.tenantID, app, f.class, f.year, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	reg, closed := newReg("APP-1", "submitted"), newReg("APP-2", "withdrawn")
	pay := func(regID, method, ref string, amount int) string {
		return fmt.Sprintf(`{"registrationId":%q,"method":%q,"reference":%s,"amount":%d,"paidOn":"2026-03-02"}`, regID, method, ref, amount)
	}
	type rp struct {
		ID, Number, Status string
	}
	rec := s.postKeyed("/registration-payments", f.acct, "key-reg-00001", pay(reg, "cash", "null", 50000))
	first := decode[rp](t, rec)
	if rec.Code != http.StatusCreated || first.Number != "REG-2026-000001" || first.Status != "paid" {
		t.Fatalf("pay = %d %s", rec.Code, rec.Body)
	}
	if rec := s.postKeyed("/registration-payments", f.acct, "key-reg-00001", pay(reg, "cash", "null", 50000)); rec.Code != http.StatusOK || decode[rp](t, rec).ID != first.ID {
		t.Errorf("replay = %d %s", rec.Code, rec.Body)
	}
	rec = s.postKeyed("/registration-payments", f.acct, "key-reg-00001", pay(reg, "cash", "null", 1))
	wantCode(t, "same key, other payment", rec, rec.Body.String(), http.StatusConflict, "idempotency_key_reused")
	rec = s.postKeyed("/registration-payments", f.acct, "key-reg-00002", pay(reg, "upi", "null", 50000))
	wantCode(t, "second paid payment", rec, rec.Body.String(), http.StatusBadRequest, "already_paid")
	rec = s.postKeyed("/registration-payments", f.acct, "key-reg-00003", pay(closed, "cash", "null", 50000))
	wantCode(t, "withdrawn registration", rec, rec.Body.String(), http.StatusBadRequest, "closed")
	rec = s.postKeyed("/registration-payments", f.acct, "key-reg-00004", pay(reg, "cheque", "null", 50000))
	wantCode(t, "cheque without number", rec, rec.Body.String(), http.StatusBadRequest, "required")
	r := s.call("POST", "/registration-payments/"+first.ID+"/cancel", f.acct, `{"reason":" "}`)
	wantCode(t, "cancel without reason", r, r.Body.String(), http.StatusBadRequest, "")
	if r := s.call("POST", "/registration-payments/"+first.ID+"/cancel", f.pria, `{"reason":"Wrong"}`); r.Code != http.StatusForbidden {
		t.Errorf("principal cancels = %d, want 403", r.Code)
	}
	if r := s.call("POST", "/registration-payments/"+first.ID+"/cancel", f.acct, `{"reason":"Wrong amount"}`); r.Code != http.StatusOK || decode[rp](t, r).Status != "cancelled" {
		t.Fatalf("cancel = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/registration-payments/"+first.ID+"/cancel", f.acct, `{"reason":"Again"}`)
	wantCode(t, "cancel twice", r, r.Body.String(), http.StatusBadRequest, "cancelled")
	rec = s.postKeyed("/registration-payments", f.acct, "key-reg-00005", pay(reg, "bank_transfer", `"NEFT-1"`, 60000))
	if rec.Code != http.StatusCreated || decode[rp](t, rec).Number != "REG-2026-000002" {
		t.Errorf("pay after cancelling = %d %s", rec.Code, rec.Body)
	}
	r = s.call("GET", "/registration-payments?q=Meera", f.pria, "")
	list := decode[struct {
		Page        struct{ Total int }
		TotalAmount int
	}](t, r)
	if r.Code != http.StatusOK || list.Page.Total != 2 || list.TotalAmount != 60000 {
		t.Errorf("list = %d %s, want 2 with only the paid one counted", r.Code, r.Body)
	}
	if _, err := s.adm.Exec(bg, `UPDATE registration_payments SET amount = 1 WHERE id = $1::uuid`, first.ID); err == nil {
		t.Error("a registration payment could be edited")
	}
	if r := s.call("GET", "/registration-payments", f.tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher = %d, want 403", r.Code)
	}
}

// TestPaymentDeclarations: a parent sees and declares only for their own child, at most what is owed, one waiting at
// a time; accepting sends it for a second Accountant's approval, which posts one receipt and tells the parent (the
// sender cannot approve it; a rejected approval sends it back for review); rejecting needs a reason and the same
// approval before the parent is told; a decision is final.
func TestPaymentDeclarations(t *testing.T) {
	f := newFeeOnlineFixture(t)
	s := f.s
	r := s.call("GET", "/me/fee-dues?studentId="+f.asha, f.parent, "")
	dues := decode[struct {
		Items []struct{ TotalDue int }
	}](t, r)
	if r.Code != http.StatusOK || len(dues.Items) != 1 || dues.Items[0].TotalDue != 250000 {
		t.Fatalf("my dues = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/me/fee-dues?studentId="+f.ravi, f.parent, ""); r.Code != http.StatusNotFound {
		t.Errorf("someone else's child = %d, want 404", r.Code)
	}
	declare := func(kid string, amount int, ref string) *http.Response {
		rec := s.call("POST", "/me/fee-declarations", f.parent, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":%d,"paidOn":"2026-04-05","method":"bank_transfer","reference":%q}`, kid, f.schedule, amount, ref))
		res := rec.Result()
		res.Header.Set("X-Body", rec.Body.String())
		return res
	}
	for name, c := range map[string]struct {
		kid    string
		amount int
		code   string
	}{"more than owed": {f.asha, 250001, "more_than_due"}, "another child": {f.ravi, 1000, "not_found"}} {
		res := declare(c.kid, c.amount, "UTR-0")
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(res.Header.Get("X-Body"), c.code) {
			t.Errorf("%s = %d %s", name, res.StatusCode, res.Header.Get("X-Body"))
		}
	}
	type decl struct {
		ID, AckNo, Status string
		ReceiptNumber     *string
	}
	rec := s.call("POST", "/me/fee-declarations", f.parent, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":100000,"paidOn":"2026-04-05","method":"bank_transfer","reference":"UTR-1"}`, f.asha, f.schedule))
	first := decode[decl](t, rec)
	if rec.Code != http.StatusCreated || first.AckNo != "ACK-000001" || first.Status != "awaiting_review" {
		t.Fatalf("declare = %d %s", rec.Code, rec.Body)
	}
	if res := declare(f.asha, 1000, "UTR-2"); res.StatusCode != http.StatusBadRequest || !strings.Contains(res.Header.Get("X-Body"), "already_waiting") {
		t.Errorf("second waiting = %d %s", res.StatusCode, res.Header.Get("X-Body"))
	}
	if r := s.call("GET", "/payment-declarations?status=awaiting_review", f.pria, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("waiting list = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/payment-declarations/"+first.ID+"/accept", f.pria, ""); r.Code != http.StatusForbidden {
		t.Errorf("principal accepts = %d, want 403", r.Code)
	}
	if r := s.call("GET", "/payment-declarations", f.parent, ""); r.Code != http.StatusForbidden {
		t.Errorf("parent reads the staff list = %d, want 403", r.Code)
	}
	send := func() {
		t.Helper()
		r := s.call("POST", "/payment-declarations/"+first.ID+"/accept", f.acct, "")
		if sent := decode[decl](t, r); r.Code != http.StatusOK || sent.Status != "awaiting_approval" || sent.ReceiptNumber != nil {
			t.Fatalf("send for approval = %d %s", r.Code, r.Body)
		}
	}
	send()
	r = s.call("POST", "/payment-declarations/"+first.ID+"/accept", f.acct, "")
	wantCode(t, "send twice", r, r.Body.String(), http.StatusBadRequest, "decided")
	if r := s.call("POST", "/payment-declarations/"+first.ID+"/reject", f.acct, `{"reason":"changed my mind"}`); r.Code != http.StatusBadRequest {
		t.Errorf("reject while it waits for approval = %d, want 400", r.Code)
	}
	if got := f.due(t, f.asha); got != 250000 {
		t.Errorf("dues while it waits for approval = %d, want 250000", got)
	}
	if r := s.call("GET", "/me/fee-declarations", f.parent, ""); !strings.Contains(r.Body.String(), `"status":"awaiting_review"`) || strings.Contains(r.Body.String(), "awaiting_approval") {
		t.Errorf("the parent sees %s, want awaiting_review", r.Body)
	}
	for who, tok := range map[string]string{"the sender": f.acct, "the principal": f.pria} {
		if code := s.decide(t, tok, first.ID, "approve"); code == http.StatusOK {
			t.Errorf("%s approved the declaration", who)
		}
	}
	// the approver says no: back to review, then sent again and approved
	if code := s.decide(t, s.secondAccountant(t), first.ID, "reject"); code != http.StatusOK {
		t.Fatalf("reject the approval = %d", code)
	}
	if r := s.call("GET", "/payment-declarations/"+first.ID, f.acct, ""); decode[decl](t, r).Status != "awaiting_review" {
		t.Errorf("after a rejected approval = %s, want awaiting_review", r.Body)
	}
	send()
	s.approveAll(t, first.ID)
	r = s.call("GET", "/payment-declarations/"+first.ID, f.acct, "")
	acc := decode[decl](t, r)
	if r.Code != http.StatusOK || acc.Status != "accepted" || acc.ReceiptNumber == nil || *acc.ReceiptNumber != "RCT-2026-000001" {
		t.Fatalf("after approval = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/payment-declarations/"+first.ID+"/accept", f.acct, "")
	wantCode(t, "accept twice", r, r.Body.String(), http.StatusBadRequest, "decided")
	if got := f.due(t, f.asha); got != 150000 {
		t.Errorf("dues after accepting = %d, want 150000", got)
	}
	var receipts int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM fee_receipts WHERE method = 'bank_transfer' AND paid_on = '2026-04-05'`).Scan(&receipts)
	if receipts != 1 {
		t.Errorf("receipts = %d, want 1 on the declared day", receipts)
	}
	rec = s.call("POST", "/me/fee-declarations", f.parent, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":50000,"paidOn":"2026-04-06","method":"upi","reference":"UPI-9"}`, f.asha, f.schedule))
	second := decode[decl](t, rec)
	r = s.call("POST", "/payment-declarations/"+second.ID+"/reject", f.acct, `{"reason":""}`)
	wantCode(t, "reject without reason", r, r.Body.String(), http.StatusBadRequest, "")
	if r := s.call("POST", "/payment-declarations/"+second.ID+"/reject", f.acct, `{"reason":"No such UPI transaction"}`); r.Code != http.StatusOK || decode[decl](t, r).Status != "awaiting_approval" ||
		!strings.Contains(r.Body.String(), `"proposed":"reject"`) || !strings.Contains(r.Body.String(), `"proposedReason":"No such UPI transaction"`) {
		t.Errorf("propose a rejection = %d %s", r.Code, r.Body)
	}
	var toldEarly int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'sunil' AND n.kind = 'fee.declaration_rejected'`).Scan(&toldEarly)
	if toldEarly != 0 {
		t.Error("the parent was told before the rejection was approved")
	}
	if r := s.call("GET", "/me/fee-declarations", f.parent, ""); strings.Contains(r.Body.String(), "No such UPI") || strings.Contains(r.Body.String(), `"proposed":"reject"`) {
		t.Errorf("the parent sees the proposed rejection: %s", r.Body)
	}
	if code := s.decide(t, f.acct, second.ID, "approve"); code == http.StatusOK {
		t.Error("the sender approved their own rejection")
	}
	s.approveAll(t, second.ID)
	if r := s.call("GET", "/payment-declarations/"+second.ID, f.acct, ""); decode[decl](t, r).Status != "rejected" || !strings.Contains(r.Body.String(), `"decisionNote":"No such UPI transaction"`) || !strings.Contains(r.Body.String(), `"proposed":null`) {
		t.Errorf("after the rejection is approved = %s", r.Body)
	}
	var told int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'sunil' AND n.kind IN ('fee.declaration_accepted', 'fee.declaration_rejected')`).Scan(&told)
	if told != 2 {
		t.Errorf("parent notifications = %d, want 2", told)
	}
	if r := s.call("GET", "/me/fee-declarations", f.parent, ""); r.Code != http.StatusOK || len(decode[struct{ Items []decl }](t, r).Items) != 2 {
		t.Errorf("my declarations = %d %s", r.Code, r.Body)
	}
	if _, err := s.adm.Exec(bg, `UPDATE fee_payment_declarations SET status = 'awaiting_review', decided_at = NULL, decision_note = NULL WHERE id = $1::uuid`, second.ID); err == nil {
		t.Error("a decided declaration was reopened")
	}
	// paid in full at the counter while it waited: the approval is refused, nothing is posted, and it can be rejected
	rec = s.call("POST", "/me/fee-declarations", f.parent, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":150000,"paidOn":"2026-04-07","method":"upi","reference":"UPI-10"}`, f.asha, f.schedule))
	third := decode[decl](t, rec)
	if r := s.call("POST", "/payment-declarations/"+third.ID+"/accept", f.acct, ""); r.Code != http.StatusOK {
		t.Fatalf("send the third = %d %s", r.Code, r.Body)
	}
	if r := s.postKeyed("/fee-collection/payments", f.acct, "key-counter-01", fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":"cash","amount":150000,"paidOn":"2026-04-08"}`, f.asha, f.schedule)); r.Code != http.StatusCreated {
		t.Fatalf("counter = %d %s", r.Code, r.Body)
	}
	if code := s.decide(t, s.secondAccountant(t), third.ID, "approve"); code != http.StatusConflict {
		t.Errorf("approve after the counter took it = %d, want 409", code)
	}
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM fee_receipts WHERE method = 'upi'`).Scan(&receipts)
	if r := s.call("GET", "/payment-declarations/"+third.ID, f.acct, ""); decode[decl](t, r).Status != "awaiting_approval" || receipts != 0 {
		t.Errorf("after a refused approval = %s, %d upi receipts", r.Body, receipts)
	}
	// back to review, a declaration cannot be rejected without going through approval, even in the database
	if code := s.decide(t, s.secondAccountant(t), third.ID, "reject"); code != http.StatusOK {
		t.Fatalf("reject the third's approval = %d", code)
	}
	if _, err := s.adm.Exec(bg, `UPDATE fee_payment_declarations SET status = 'rejected', decision_note = 'x', decided_at = now() WHERE id = $1::uuid`, third.ID); err == nil {
		t.Error("a declaration was rejected without approval")
	}
}

// TestGatewayPayments: a parent starts an online payment (idempotent, at most what is owed, own child only); staff look
// it up by reference and check it; once paid one receipt is posted (method online); a failed one posts nothing; one
// paid after the fee was settled at the counter is flagged for review instead.
func TestGatewayPayments(t *testing.T) {
	f := newFeeOnlineFixture(t)
	s := f.s
	start := func(key string, kid string, amount int) (int, string) {
		rec := s.postKeyed("/me/fee-payments", f.parent, key, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":%d}`, kid, f.schedule, amount))
		return rec.Code, rec.Body.String()
	}
	type gw struct {
		ID, Ref, Status string
		CheckoutURL     *string `json:"checkoutUrl"`
		ReceiptNumber   *string
		ReviewNote      *string
	}
	parse := func(body string) gw {
		var x gw
		r := httptestRecorder(body)
		x = decode[gw](t, r)
		return x
	}
	if code, body := start("key-gw-00000", f.asha, 250001); code != http.StatusBadRequest || !strings.Contains(body, "more_than_due") {
		t.Errorf("more than owed = %d %s", code, body)
	}
	if code, body := start("key-gw-0000x", f.ravi, 1000); code != http.StatusBadRequest || !strings.Contains(body, "not_found") {
		t.Errorf("another child = %d %s", code, body)
	}
	code, body := start("key-gw-00001", f.asha, 100000)
	g1 := parse(body)
	if code != http.StatusCreated || g1.Status != "pending" || g1.CheckoutURL == nil || !strings.HasPrefix(g1.Ref, "GW-") {
		t.Fatalf("start = %d %s", code, body)
	}
	if code, body := start("key-gw-00001", f.asha, 100000); code != http.StatusOK || parse(body).ID != g1.ID {
		t.Errorf("replay = %d %s", code, body)
	}
	if code, _ := start("key-gw-00001", f.asha, 5); code != http.StatusConflict {
		t.Errorf("same key, other payment = %d, want 409", code)
	}
	if r := s.call("GET", "/payment-gateway-status/"+strings.ToLower(g1.Ref), f.pria, ""); r.Code != http.StatusOK || decode[gw](t, r).ID != g1.ID {
		t.Errorf("look up by reference = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/payment-gateway-status/"+g1.ID+"/check", f.acct, ""); r.Code != http.StatusOK || decode[gw](t, r).Status != "pending" {
		t.Errorf("check pending = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/payment-gateway-status/"+g1.ID+"/check", f.pria, ""); r.Code != http.StatusForbidden {
		t.Errorf("principal checks = %d, want 403", r.Code)
	}
	r := s.call("POST", "/payment-gateway-status/"+g1.ID+"/sandbox-settle", f.acct, `{"status":"paid"}`)
	paid := decode[gw](t, r)
	if r.Code != http.StatusOK || paid.Status != "paid" || paid.ReceiptNumber == nil || *paid.ReceiptNumber != "RCT-2026-000001" {
		t.Fatalf("settle paid = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/payment-gateway-status/"+g1.ID+"/check", f.acct, ""); decode[gw](t, r).ReceiptNumber == nil {
		t.Errorf("check after paid = %s", r.Body)
	}
	var online int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM fee_receipts WHERE method = 'online'`).Scan(&online)
	if online != 1 || f.due(t, f.asha) != 150000 {
		t.Errorf("online receipts = %d, dues %d", online, f.due(t, f.asha))
	}
	// a failed payment posts nothing; one paid after the counter settled the fee is flagged
	_, body = start("key-gw-00002", f.asha, 150000)
	g2 := parse(body)
	_, body = start("key-gw-00003", f.asha, 10000)
	g3 := parse(body)
	if r := s.call("POST", "/payment-gateway-status/"+g3.ID+"/sandbox-settle", f.acct, `{"status":"failed"}`); r.Code != http.StatusOK || decode[gw](t, r).Status != "failed" {
		t.Errorf("settle failed = %d %s", r.Code, r.Body)
	}
	if rec := s.postKeyed("/fee-collection/payments", f.acct, "key-counter-01", fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":"cash","amount":150000,"paidOn":"2026-04-08"}`, f.asha, f.schedule)); rec.Code != http.StatusCreated {
		t.Fatalf("counter = %d %s", rec.Code, rec.Body)
	}
	r = s.call("POST", "/payment-gateway-status/"+g2.ID+"/sandbox-settle", f.acct, `{"status":"paid"}`)
	late := decode[gw](t, r)
	if r.Code != http.StatusOK || late.Status != "paid" || late.ReceiptNumber != nil || late.ReviewNote == nil {
		t.Errorf("paid after the counter = %d %s, want paid with a review note and no receipt", r.Code, r.Body)
	}
	if r := s.call("GET", "/payment-gateway-status?needsReview=true", f.acct, ""); decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("needs review = %s", r.Body)
	}
	if r := s.call("GET", "/me/fee-payments", f.parent, ""); len(decode[struct{ Items []gw }](t, r).Items) != 3 {
		t.Errorf("my payments = %s", r.Body)
	}
	if r := s.call("GET", "/payment-gateway-status", f.tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher = %d, want 403", r.Code)
	}
	if _, err := s.adm.Exec(bg, `UPDATE fee_gateway_payments SET status = 'pending' WHERE id = $1::uuid`, g1.ID); err == nil {
		t.Error("a paid gateway payment went back to pending")
	}
}

func httptestRecorder(body string) *httptest.ResponseRecorder {
	r := httptest.NewRecorder()
	_, _ = r.WriteString(body)
	return r
}

// Founder A-35: a parent's fee screens follow the Parent role. Without slf.fee_dues.view the three lists are refused
// (403), without slf.fee_dues.create declaring and paying online are refused; an account with no role gets 403 on all
// five. The refusal comes before the service, so nothing is written.
func TestParentFeeOperationsNeedPermissions(t *testing.T) {
	f := newFeeOnlineFixture(t)
	s := f.s
	gets := []string{"/me/fee-dues?studentId=" + f.asha, "/me/fee-declarations", "/me/fee-payments"}
	declare := func() *httptest.ResponseRecorder {
		return s.call("POST", "/me/fee-declarations", f.parent, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":1000,"paidOn":"2026-04-05","method":"upi","reference":"UPI-P"}`, f.asha, f.schedule))
	}
	pay := func(key string) *httptest.ResponseRecorder {
		return s.postKeyed("/me/fee-payments", f.parent, key, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"amount":1000}`, f.asha, f.schedule))
	}
	for _, p := range gets {
		if r := s.call("GET", p, f.parent, ""); r.Code != http.StatusOK {
			t.Fatalf("with the Parent role GET %s = %d %s", p, r.Code, r.Body)
		}
	}
	deny := func(code string) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, $3, 'deny', 'test')`,
			s.tenantID, f.parentID, code); err != nil {
			t.Fatal(err)
		}
	}
	count := func(table string) int {
		t.Helper()
		var n int
		if err := s.adm.QueryRow(bg, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	clear := func() {
		t.Helper()
		if _, err := s.adm.Exec(bg, `DELETE FROM user_permission_overrides WHERE user_id = $1::uuid`, f.parentID); err != nil {
			t.Fatal(err)
		}
	}

	// create taken away: declaring and paying are refused and write nothing; the lists stay
	deny("slf.fee_dues.create")
	decls, pays := count("fee_payment_declarations"), count("fee_gateway_payments")
	r := declare()
	wantCode(t, "declare without create", r, r.Body.String(), http.StatusForbidden, "permission_denied")
	r = pay("k-denied")
	wantCode(t, "pay without create", r, r.Body.String(), http.StatusForbidden, "permission_denied")
	if count("fee_payment_declarations") != decls || count("fee_gateway_payments") != pays {
		t.Error("a refused request wrote a row")
	}
	for _, p := range gets {
		if r := s.call("GET", p, f.parent, ""); r.Code != http.StatusOK {
			t.Errorf("GET %s with view but no create = %d", p, r.Code)
		}
	}

	// view taken away instead: the lists go, declaring and paying still work
	clear()
	deny("slf.fee_dues.view")
	for _, p := range gets {
		r := s.call("GET", p, f.parent, "")
		wantCode(t, "GET "+p+" without view", r, r.Body.String(), http.StatusForbidden, "permission_denied")
	}
	if r := declare(); r.Code != http.StatusCreated {
		t.Fatalf("declare with create but no view = %d %s", r.Code, r.Body)
	}
	if r := pay("k-allowed"); r.Code != http.StatusCreated {
		t.Fatalf("pay with create but no view = %d %s", r.Code, r.Body)
	}

	// no Parent role at all (an account linked by hand in the database): all five are refused
	clear()
	if _, err := s.adm.Exec(bg, `DELETE FROM user_roles WHERE user_id = $1::uuid`, f.parentID); err != nil {
		t.Fatal(err)
	}
	for _, p := range gets {
		r := s.call("GET", p, f.parent, "")
		wantCode(t, "GET "+p+" without a role", r, r.Body.String(), http.StatusForbidden, "permission_denied")
	}
	r = declare()
	wantCode(t, "declare without a role", r, r.Body.String(), http.StatusForbidden, "permission_denied")
	r = pay("k-norole")
	wantCode(t, "pay without a role", r, r.Body.String(), http.StatusForbidden, "permission_denied")
}
