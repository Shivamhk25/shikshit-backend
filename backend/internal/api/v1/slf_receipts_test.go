package apiv1_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	apiv1 "github.com/Shivamhk25/shikshit-backend/backend/internal/api/v1"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// Put makes the fake store a storage.ObjectWriter, like the real one.
func (f *fakeStore) Put(_ context.Context, key, _ string, body []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = body
	return nil
}

// receiptsFixture adds counter receipts to feeOnlineFixture: one for Asha (the parent's child) and one for Ravi (not
// the parent's), and a student account for Ravi holding the Student role.
type receiptsFixture struct {
	feeOnlineFixture
	ashaReceipt, raviReceipt, raviToken, raviUser string
}

func newReceiptsFixture(t *testing.T) receiptsFixture {
	t.Helper()
	f := receiptsFixture{feeOnlineFixture: newFeeOnlineFixture(t)}
	s := f.s
	post := func(kid, key string) string {
		t.Helper()
		r := s.postKeyed("/fee-collection/payments", f.acct, key, fmt.Sprintf(`{"studentId":%q,"scheduleId":%q,"method":"cash","reference":null,"amount":100000,"paidOn":"2026-04-08"}`, kid, f.schedule))
		if r.Code != http.StatusCreated {
			t.Fatalf("post = %d %s", r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	f.ashaReceipt, f.raviReceipt = post(f.asha, "key-asha-0001"), post(f.ravi, "key-ravi-0001")
	hash, _ := identity.HashPassword(password)
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id) VALUES ($1, 'ravi', 'Ravi', 'active', $2, 'student', $3::uuid) RETURNING id::text`,
		s.tenantID, hash, f.ravi).Scan(&f.raviUser); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2::uuid, id FROM roles WHERE tenant_id = $1 AND code = 'student'`, s.tenantID, f.raviUser); err != nil {
		t.Fatal(err)
	}
	f.raviToken = s.signIn(t, "ravi").AccessToken
	return f
}

func (f receiptsFixture) audits(t *testing.T, user, receipt string) int {
	t.Helper()
	var n int
	if err := f.s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'fee.receipt_view' AND actor_id = $1::uuid AND resource_id = $2`, user, receipt).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// SLF-07: a parent opens the receipt of their own child (PDF and 5-minute link, both audited); a receipt of another
// family's child is 404 and not audited; a student account opens its own receipt and nobody else's.
func TestMyFeeReceipts(t *testing.T) {
	f := newReceiptsFixture(t)
	s := f.s
	pdfPath := func(id string) string { return "/me/fee-receipts/" + id + "/receipt.pdf" }
	linkPath := func(id string) string { return "/me/fee-receipts/" + id + "/link" }

	r := s.call("GET", pdfPath(f.ashaReceipt), f.parent, "")
	if r.Code != http.StatusOK || !strings.HasPrefix(r.Body.String(), "%PDF") || !strings.Contains(r.Header().Get("Content-Disposition"), `filename="receipt-`) {
		t.Fatalf("own child's receipt = %d %q", r.Code, r.Header().Get("Content-Disposition"))
	}
	staff := s.call("GET", "/payments/"+f.ashaReceipt+"/receipt.pdf", f.acct, "")
	if staff.Code != http.StatusOK || staff.Body.Len() != r.Body.Len() {
		t.Errorf("staff PDF = %d, %d bytes; parent PDF %d bytes, want the same PDF", staff.Code, staff.Body.Len(), r.Body.Len())
	}
	if n := f.audits(t, f.parentID, f.ashaReceipt); n != 1 {
		t.Errorf("audited views = %d, want 1", n)
	}

	r = s.call("GET", linkPath(f.ashaReceipt), f.parent, "")
	if r.Code != http.StatusOK {
		t.Fatalf("link = %d %s", r.Code, r.Body)
	}
	link := decode[struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expiresAt"`
	}](t, r)
	u, _ := url.Parse(link.URL)
	key := strings.TrimPrefix(u.Path, "/")
	if want := "t/" + s.tenantID + "/fee_receipt/" + f.ashaReceipt + ".pdf"; key != want || u.Query().Get("ttl") != "5m0s" || u.Query().Get("ct") != "application/pdf" ||
		!strings.HasPrefix(u.Query().Get("cd"), "inline; filename=\"receipt-") {
		t.Errorf("link = %s, want key %s, 5 minutes, inline PDF", link.URL, want)
	}
	if d := time.Until(link.ExpiresAt); d < 4*time.Minute || d > 6*time.Minute {
		t.Errorf("expiresAt in %s, want about 5 minutes", d)
	}
	if b := s.store.objects[key]; !strings.HasPrefix(string(b), "%PDF") {
		t.Errorf("stored object = %d bytes, want the PDF", len(b))
	}
	if n := f.audits(t, f.parentID, f.ashaReceipt); n != 2 {
		t.Errorf("audited views = %d, want 2", n)
	}

	// another family's receipt, an unknown id: 404, nothing audited, nothing stored
	for _, id := range []string{f.raviReceipt, "00000000-0000-4000-8000-000000000001"} {
		for _, p := range []string{pdfPath(id), linkPath(id)} {
			r := s.call("GET", p, f.parent, "")
			wantCode(t, "parent GET "+p, r, r.Body.String(), http.StatusNotFound, "not_found")
		}
	}
	if n := f.audits(t, f.parentID, f.raviReceipt); n != 0 {
		t.Errorf("refused views audited = %d", n)
	}
	if _, ok := s.store.objects["t/"+s.tenantID+"/fee_receipt/"+f.raviReceipt+".pdf"]; ok {
		t.Error("a refused receipt was written to storage")
	}

	// a "no access" link hides the child's receipts too
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE student_id = $1::uuid`, f.asha); err != nil {
		t.Fatal(err)
	}
	r = s.call("GET", pdfPath(f.ashaReceipt), f.parent, "")
	wantCode(t, "no-access child", r, r.Body.String(), http.StatusNotFound, "not_found")
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = false WHERE student_id = $1::uuid`, f.asha); err != nil {
		t.Fatal(err)
	}

	// a student account: its own receipt, not Asha's
	if r := s.call("GET", pdfPath(f.raviReceipt), f.raviToken, ""); r.Code != http.StatusOK || !strings.HasPrefix(r.Body.String(), "%PDF") {
		t.Errorf("student's own receipt = %d", r.Code)
	}
	r = s.call("GET", pdfPath(f.ashaReceipt), f.raviToken, "")
	wantCode(t, "student, another student's receipt", r, r.Body.String(), http.StatusNotFound, "not_found")

	// a deleted student's receipts are gone for the family
	if _, err := s.adm.Exec(bg, `UPDATE students SET deleted_at = now() WHERE id = $1::uuid`, f.asha); err != nil {
		t.Fatal(err)
	}
	r = s.call("GET", pdfPath(f.ashaReceipt), f.parent, "")
	wantCode(t, "deleted child", r, r.Body.String(), http.StatusNotFound, "not_found")
}

// SLF-07: both operations need slf.fee_dues.view (403 before any read); staff without it are refused even for a
// receipt they could open at the counter; with the Fees module off they do not exist (404).
func TestMyFeeReceiptsNeedPermissionAndModule(t *testing.T) {
	f := newReceiptsFixture(t)
	s := f.s
	paths := []string{"/me/fee-receipts/" + f.ashaReceipt + "/receipt.pdf", "/me/fee-receipts/" + f.ashaReceipt + "/link"}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, 'slf.fee_dues.view', 'deny', 'test')`,
		s.tenantID, f.parentID); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		r := s.call("GET", p, f.parent, "")
		wantCode(t, "parent without view GET "+p, r, r.Body.String(), http.StatusForbidden, "permission_denied")
		r = s.call("GET", p, f.tina, "")
		wantCode(t, "teacher GET "+p, r, r.Body.String(), http.StatusForbidden, "permission_denied")
		r = s.call("GET", p, "", "")
		wantCode(t, "anonymous GET "+p, r, r.Body.String(), http.StatusUnauthorized, "")
	}
	if n := f.audits(t, f.parentID, f.ashaReceipt); n != 0 {
		t.Errorf("refused views audited = %d", n)
	}
	if _, err := s.adm.Exec(bg, `DELETE FROM user_permission_overrides WHERE user_id = $1::uuid`, f.parentID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'fee'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		r := s.call("GET", p, f.parent, "")
		wantCode(t, "Fees off GET "+p, r, r.Body.String(), http.StatusNotFound, "not_found")
	}
}

// Without file storage the link answers 503 storage_unavailable (the PDF itself still works).
func TestMyFeeReceiptLinkWithoutStorage(t *testing.T) {
	resp, err := apiv1.New("test").GetMyFeeReceiptLink(context.Background(), gen.GetMyFeeReceiptLinkRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitGetMyFeeReceiptLinkResponse(rec); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "storage_unavailable") {
		t.Errorf("no storage = %d %s", rec.Code, rec.Body)
	}
}
