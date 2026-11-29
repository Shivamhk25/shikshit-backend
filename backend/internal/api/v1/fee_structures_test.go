package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestFeeStructuresSaveAWholeClass: the Accountant sets the amounts of a class for a year in one go (paise); the
// Principal and Registrar read them; a Teacher is refused. A save is all or nothing, saving the same amounts changes
// nothing, null removes an amount, an inactive fee type cannot be added, and a fee type with an amount cannot be
// deleted. Every change is audited with its old value.
func TestFeeStructuresSaveAWholeClass(t *testing.T) {
	s := newAccessStack(t)
	acct, pria, clerk, tina, boss := s.signIn(t, "acct").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "boss").AccessToken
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
	cat := mk(acct, "/fee-categories", `{"code":"TUI","name":"Tuition"}`)
	ft := func(code, status string) string {
		return mk(acct, "/fee-types", fmt.Sprintf(`{"code":%q,"name":%q,"categoryId":%q,"frequency":"monthly","applicability":"all","status":%q}`, code, code, cat, status))
	}
	tuition, bus, old := ft("TF", "active"), ft("BUS", "active"), ft("OLD", "inactive")
	get := fmt.Sprintf("/fee-structures?yearId=%s&classId=%s", year, class)
	save := func(items ...string) string {
		return fmt.Sprintf(`{"yearId":%q,"classId":%q,"items":[%s]}`, year, class, strings.Join(items, ","))
	}
	item := func(id, amount string) string { return fmt.Sprintf(`{"feeTypeId":%q,"amount":%s}`, id, amount) }
	type matrix struct {
		Total int
		Rows  []struct {
			FeeTypeID string `json:"feeTypeId"`
			Amount    *int
		}
	}
	type result struct{ Created, Updated, Removed, Unchanged int }

	m := decode[matrix](t, s.call("GET", get, acct, ""))
	if len(m.Rows) != 2 || m.Total != 0 {
		t.Errorf("empty matrix = %+v, want the two active fee types, nothing set", m)
	}
	r := s.call("PUT", "/fee-structures", acct, save(item(tuition, "250000"), item(bus, "120000")))
	if r.Code != http.StatusOK {
		t.Fatalf("save = %d %s", r.Code, r.Body)
	}
	if got := decode[result](t, r); got != (result{Created: 2}) {
		t.Errorf("first save = %+v", got)
	}
	if m := decode[matrix](t, s.call("GET", get, acct, "")); m.Total != 370000 {
		t.Errorf("total after the first save = %d, want 370000 (2500 + 1200 rupees)", m.Total)
	}
	if got := decode[result](t, s.call("PUT", "/fee-structures", acct, save(item(tuition, "250000"), item(bus, "120000")))); got != (result{Unchanged: 2}) {
		t.Errorf("same save = %+v", got)
	}
	if got := decode[result](t, s.call("PUT", "/fee-structures", acct, save(item(tuition, "260000"), item(bus, "null")))); got != (result{Updated: 1, Removed: 1}) {
		t.Errorf("change and remove = %+v", got)
	}
	if m := decode[matrix](t, s.call("GET", get, pria, "")); m.Total != 260000 {
		t.Errorf("principal reads total = %d", m.Total)
	}
	for name, b := range map[string]string{
		"zero":              save(item(tuition, "0")),
		"too much":          save(item(tuition, "1000000001")),
		"inactive fee type": save(item(old, "1000")),
		"unknown fee type":  save(item("00000000-0000-4000-8000-000000000000", "1000")),
		"listed twice":      save(item(tuition, "1000"), item(tuition, "2000")),
		"good then bad":     save(item(bus, "5000"), item(old, "1000")),
	} {
		if r := s.call("PUT", "/fee-structures", acct, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	// the refused saves kept nothing: bus is still not set, tuition unchanged
	for _, row := range decode[matrix](t, s.call("GET", get, acct, "")).Rows {
		if row.FeeTypeID == bus && row.Amount != nil || row.FeeTypeID == tuition && (row.Amount == nil || *row.Amount != 260000) {
			t.Errorf("after refusals: %s = %v", row.FeeTypeID, row.Amount)
		}
	}
	if r := s.call("GET", fmt.Sprintf("/fee-structures?yearId=%s&classId=00000000-0000-4000-8000-000000000000", year), acct, ""); r.Code != http.StatusNotFound {
		t.Errorf("unknown class = %d", r.Code)
	}
	if r := s.call("DELETE", "/fee-types/"+tuition, acct, ""); r.Code != http.StatusConflict {
		t.Errorf("delete fee type with an amount = %d, want 409", r.Code)
	}
	if r := s.call("GET", get, clerk, ""); r.Code != http.StatusOK {
		t.Errorf("registrar read = %d", r.Code)
	}
	for name, tok := range map[string]string{"principal": pria, "registrar": clerk} {
		if r := s.call("PUT", "/fee-structures", tok, save(item(tuition, "1"))); r.Code != http.StatusForbidden {
			t.Errorf("%s save = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("GET", get, tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher read = %d, want 403", r.Code)
	}
	var n int
	var before string
	_ = s.adm.QueryRow(bg, `SELECT count(*), COALESCE(max(after::text), '') FROM audit_log WHERE action = 'fee_structures.save'`).Scan(&n, &before)
	if n != 2 || !strings.Contains(before, `"before"`) {
		t.Errorf("audit: %d saves (want 2, the unchanged one is not recorded), %s", n, before)
	}
}
