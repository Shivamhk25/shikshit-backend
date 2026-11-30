package apiv1_test

import (
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// dutyUser adds a user holding one of the institute's default roles (by template code) and signs them in. It returns
// the user's id and token.
func (s accessStack) dutyUser(t *testing.T, name, role string) (string, string) {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, name, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if role != "" {
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
			t.Fatal(err)
		}
	}
	return uid, s.signIn(t, name).AccessToken
}

// dutyMatrix checks the default access to one duty resource: the Admin and the Principal manage it; the Registrar, a
// Teacher (whose class-section grant reads these school masters school-wide, as with rooms) and the HR manager read
// but every write is refused; the Accountant and a user with no role are refused everything; anonymous callers get
// 401. The screen is offered to exactly the people who may read.
func (s accessStack) dutyMatrix(t *testing.T, list, one, body, screen string) {
	t.Helper()
	_, hr := s.dutyUser(t, "hrm", "hr_manager")
	clerk, tina, acct, nobody := s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	writes := [][3]string{{"POST", list, body}, {"PUT", one, body}, {"DELETE", one, ""}}
	for name, tok := range map[string]string{"registrar": clerk, "teacher": tina, "hr manager": hr} {
		for _, p := range []string{list, one} {
			if r := s.call("GET", p, tok, ""); r.Code != http.StatusOK {
				t.Errorf("%s GET %s = %d", name, p, r.Code)
			}
		}
		for _, o := range writes {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		for _, o := range append([][3]string{{"GET", list, ""}, {"GET", one, ""}}, writes...) {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, o := range append([][3]string{{"GET", list, ""}, {"GET", one, ""}}, writes...) {
		if r := s.call(o[0], o[1], "", o[2]); r.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s = %d, want 401", o[0], o[1], r.Code)
		}
	}
	for user, want := range map[string]bool{"boss": true, "pria": true, "clerk": true, "tina": true, "hrm": true, "acct": false, "nobody": false} {
		got, _ := s.access(t, user)
		seen := false
		for _, n := range got.Workspace.Navigation {
			seen = seen || n.ScreenID == screen
		}
		if seen != want {
			t.Errorf("%s offered screen %s = %v, want %v", user, screen, seen, want)
		}
	}
}

// dutyTotal returns the total of a list the caller may read.
func (s accessStack) dutyTotal(t *testing.T, path, tok string) int {
	t.Helper()
	r := s.call("GET", path, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, r.Code, r.Body)
	}
	return decode[struct{ Page struct{ Total int } }](t, r).Page.Total
}

// dutyRival adds a second institute for cross-tenant checks.
func (s accessStack) dutyRival(t *testing.T) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// dutyAudit counts audit rows of one resource type in the demo institute.
func (s accessStack) dutyAudit(t *testing.T, resourceType string) int {
	t.Helper()
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND resource_type = $2`, s.tenantID, resourceType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// dutyNotFoundElsewhere checks that another institute's record cannot be read, changed or deleted.
func (s accessStack) dutyNotFoundElsewhere(t *testing.T, one, tok, body string) {
	t.Helper()
	for _, o := range [][3]string{{"GET", one, ""}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s %s = %d, want 404", o[0], o[1], r.Code)
		}
	}
}

// TestDutyTypesFollowThePermissionMatrix: the Principal manages duty types (ACA-25); see dutyMatrix for everyone else.
// Codes are unique in any case and reusable after a delete, times come in pairs with the end after the start, another
// institute's types are invisible, and every change is audited.
func TestDutyTypesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	body := `{"code":"GATE","name":"Gate duty","staffType":"any","startTime":"07:30","endTime":"08:15","staffNeeded":2,"needsFreePeriod":true}`
	rec := s.call("POST", "/duty-types", pria, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Status, StartTime string
		StaffNeeded           int
		NeedsFreePeriod       bool
	}](t, rec)
	if got.Status != "active" || got.StartTime != "07:30" || got.StaffNeeded != 2 || !got.NeedsFreePeriod {
		t.Errorf("created = %+v", got)
	}
	one := "/duty-types/" + got.ID
	s.dutyMatrix(t, "/duty-types", one, body, "duty_types")

	for name, b := range map[string]string{
		"code taken (any case)": `{"code":"gate","name":"Again","staffType":"any","staffNeeded":1}`,
		"start without end":     `{"code":"D2","name":"x","staffType":"any","staffNeeded":1,"startTime":"08:00"}`,
		"end before start":      `{"code":"D3","name":"x","staffType":"any","staffNeeded":1,"startTime":"09:00","endTime":"08:00"}`,
		"no staff needed":       `{"code":"D4","name":"x","staffType":"any","staffNeeded":0}`,
		"unknown staff type":    `{"code":"D5","name":"x","staffType":"everyone","staffNeeded":1}`,
	} {
		if r := s.call("POST", "/duty-types", pria, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	rival := s.dutyRival(t)
	var rivalType string
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_types (tenant_id, code, name, staff_type) VALUES ($1, 'GATE2', 'Rival gate', 'any') RETURNING id::text`, rival).Scan(&rivalType); err != nil {
		t.Fatal(err)
	}
	s.dutyNotFoundElsewhere(t, "/duty-types/"+rivalType, pria, body)
	if n := s.dutyTotal(t, "/duty-types?staffType=any", pria); n != 1 {
		t.Errorf("duty types for anyone = %d, want 1 (own institute only)", n)
	}
	if r := s.call("PUT", one, pria, `{"code":"GATE","name":"Gate duty","staffType":"non_teaching","staffNeeded":1,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("edit = %d %s", r.Code, r.Body)
	}
	if n := s.dutyTotal(t, "/duty-types?status=inactive&staffType=non_teaching", pria); n != 1 {
		t.Errorf("inactive non-teaching types = %d, want 1", n)
	}
	if r := s.call("DELETE", one, s.signIn(t, "boss").AccessToken, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	if r := s.call("GET", one, pria, ""); r.Code != http.StatusNotFound {
		t.Errorf("GET deleted = %d", r.Code)
	}
	if r := s.call("POST", "/duty-types", pria, body); r.Code != http.StatusCreated {
		t.Errorf("reuse a deleted type's code = %d %s", r.Code, r.Body)
	}
	if n := s.dutyAudit(t, "duty_type"); n < 4 {
		t.Errorf("audit rows = %d, want at least 4", n)
	}
}
