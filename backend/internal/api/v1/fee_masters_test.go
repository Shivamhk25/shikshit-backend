package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
)

// TestFeeCategoriesAndTypesFollowThePermissionMatrix: the Accountant manages fee categories and fee types; the
// Principal and the Registrar only read them; a Teacher and a user with no role are refused. A fee type needs an
// existing, active category and valid choices; a category in use cannot be deleted. Every change is audited.
func TestFeeCategoriesAndTypesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	acct, pria, clerk, tina, nobody := s.signIn(t, "acct").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "nobody").AccessToken

	rec := s.call("POST", "/fee-categories", acct, `{"code":"TUI","name":"Tuition"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("accountant create category = %d %s", rec.Code, rec.Body)
	}
	cat := decode[idBody](t, rec).ID
	catOne := "/fee-categories/" + cat
	old := decode[idBody](t, s.call("POST", "/fee-categories", acct, `{"code":"OLD","name":"Old","status":"inactive"}`)).ID
	ft := func(category, freq, appl string) string {
		return fmt.Sprintf(`{"code":"TF","name":"Tuition fee","categoryId":%q,"frequency":%q,"applicability":%q,"isRefundable":false}`, category, freq, appl)
	}
	body := ft(cat, "monthly", "all")
	rec = s.call("POST", "/fee-types", acct, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("accountant create type = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct{ ID, CategoryName, Status string }](t, rec)
	if got.CategoryName != "Tuition" || got.Status != "active" {
		t.Errorf("created type = %+v", got)
	}
	typeOne := "/fee-types/" + got.ID

	for name, tok := range map[string]string{"teacher": tina, "nobody": nobody} {
		for _, o := range [][3]string{{"GET", "/fee-categories", ""}, {"GET", catOne, ""}, {"GET", "/fee-types", ""}, {"POST", "/fee-types", body}, {"DELETE", typeOne, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for name, tok := range map[string]string{"principal": pria, "registrar": clerk} {
		for _, p := range []string{"/fee-categories", catOne, "/fee-types", typeOne} {
			if r := s.call("GET", p, tok, ""); r.Code != http.StatusOK {
				t.Errorf("%s GET %s = %d", name, p, r.Code)
			}
		}
		for _, o := range [][3]string{{"POST", "/fee-categories", `{"code":"X","name":"X"}`}, {"PUT", catOne, `{"code":"TUI","name":"T"}`}, {"POST", "/fee-types", body}, {"PUT", typeOne, body}, {"DELETE", typeOne, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}

	for name, b := range map[string]string{
		"duplicate code":    body,
		"unknown category":  ft("00000000-0000-4000-8000-000000000000", "monthly", "all"),
		"inactive category": `{"code":"T2","name":"x","categoryId":"` + old + `","frequency":"once","applicability":"all"}`,
		"bad frequency":     `{"code":"T3","name":"x","categoryId":"` + cat + `","frequency":"weekly","applicability":"all"}`,
		"bad applicability": `{"code":"T4","name":"x","categoryId":"` + cat + `","frequency":"once","applicability":"some"}`,
		"empty name":        `{"code":"T5","name":" ","categoryId":"` + cat + `","frequency":"once","applicability":"all"}`,
	} {
		if r := s.call("POST", "/fee-types", acct, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := s.call("POST", "/fee-categories", acct, `{"code":"tui","name":"Again"}`); r.Code != http.StatusBadRequest {
		t.Errorf("duplicate category code (any case) = %d", r.Code)
	}
	// a type already in a category that later turns inactive can still be edited
	if r := s.call("PUT", catOne, acct, `{"code":"TUI","name":"Tuition","status":"inactive"}`); r.Code != http.StatusOK {
		t.Fatalf("deactivate category = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", typeOne, acct, ft(cat, "quarterly", "new_students")); r.Code != http.StatusOK {
		t.Errorf("edit type in a now-inactive category = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/fee-types?frequency=quarterly&categoryId="+cat, acct, ""); r.Code != http.StatusOK || decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("filter = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", catOne, acct, ""); r.Code != http.StatusConflict {
		t.Errorf("delete category in use = %d, want 409", r.Code)
	}
	if r := s.call("DELETE", typeOne, acct, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete type = %d", r.Code)
	}
	if r := s.call("DELETE", catOne, acct, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete unused category = %d", r.Code)
	}
	var n int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE resource_type IN ('fee_category', 'fee_type')`).Scan(&n)
	if n < 7 {
		t.Errorf("audit rows = %d, want at least 7", n)
	}
}
