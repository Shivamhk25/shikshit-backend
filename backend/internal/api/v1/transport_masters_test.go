package apiv1_test

import (
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// transportUser adds a user holding one of the institute's default roles (by template code) and signs them in.
func (s accessStack) transportUser(t *testing.T, name, role string) string {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, name, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
		t.Fatal(err)
	}
	return s.signIn(t, name).AccessToken
}

// transportMatrix checks the default access to one transport master: the Principal and the Accountant read but every
// write is refused; a Teacher, the Registrar, a user with no role and a Driver (whose transport grants are limited to
// an assigned route that the masters cannot apply yet) are refused everything; the screen is offered to the Transport
// manager and the Principal, never to a Driver.
func (s accessStack) transportMatrix(t *testing.T, list, one, body, screen string) {
	t.Helper()
	drv := s.transportUser(t, "drv", "driver")
	pria, acct, clerk, tina, nobody := s.signIn(t, "pria").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "nobody").AccessToken
	writes := [][3]string{{"POST", list, body}, {"PUT", one, body}, {"DELETE", one, ""}}
	for name, tok := range map[string]string{"principal": pria, "accountant": acct} {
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
	for name, tok := range map[string]string{"teacher": tina, "registrar": clerk, "nobody": nobody, "driver": drv} {
		for _, o := range append([][3]string{{"GET", list, ""}, {"GET", one, ""}}, writes...) {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	if r := s.call("GET", list, "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous GET %s = %d", list, r.Code)
	}
	for user, want := range map[string]bool{"tman": true, "pria": true, "drv": false} {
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

// listTotal returns the total of a list the caller may read.
func (s accessStack) listTotal(t *testing.T, path, tok string) int {
	t.Helper()
	r := s.call("GET", path, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, r.Code, r.Body)
	}
	return decode[struct{ Page struct{ Total int } }](t, r).Page.Total
}

// rivalInstitute adds a second institute for cross-tenant checks.
func (s accessStack) rivalInstitute(t *testing.T) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// auditRows counts audit rows of one resource type in the demo institute.
func (s accessStack) auditRows(t *testing.T, resourceType string) int {
	t.Helper()
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND resource_type = $2`, s.tenantID, resourceType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTransportStopsFollowThePermissionMatrix: the Transport manager manages stops (TRN-13); see transportMatrix for
// everyone else. Codes are unique in any case, a position needs both coordinates, the zone filter ignores case, another
// institute's stops are invisible, and every change is audited.
func TestTransportStopsFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	body := `{"code":"S1","name":"Gandhi Chowk","zone":"North","landmark":"Near the post office","latitude":19.07609,"longitude":72.877426}`
	rec := s.call("POST", "/transport-stops", tm, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("transport manager create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Status string
		Latitude   *float64
	}](t, rec)
	if got.Status != "active" || got.Latitude == nil || *got.Latitude != 19.07609 {
		t.Errorf("created = %+v", got)
	}
	one := "/transport-stops/" + got.ID
	s.transportMatrix(t, "/transport-stops", one, body, "transport_stops")

	for name, b := range map[string]string{
		"code taken (any case)": `{"code":"s1","name":"Again"}`,
		"half a position":       `{"code":"S3","name":"x","latitude":19.1}`,
		"latitude out of range": `{"code":"S4","name":"x","latitude":91,"longitude":72}`,
		"blank name":            `{"code":"S5","name":" "}`,
	} {
		if r := s.call("POST", "/transport-stops", tm, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	rival := s.rivalInstitute(t)
	var rivalStop string
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_stops (tenant_id, code, name, zone) VALUES ($1, 'S2', 'Rival stop', 'North') RETURNING id::text`, rival).Scan(&rivalStop); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][3]string{{"GET", "/transport-stops/" + rivalStop, ""}, {"PUT", "/transport-stops/" + rivalStop, body}, {"DELETE", "/transport-stops/" + rivalStop, ""}} {
		if r := s.call(o[0], o[1], tm, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	if n := s.listTotal(t, "/transport-stops?zone=north", tm); n != 1 {
		t.Errorf("stops in zone north (any case) = %d, want 1 (own institute only)", n)
	}
	if r := s.call("PUT", one, tm, `{"code":"S1","name":"Gandhi Chowk","status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("edit = %d %s", r.Code, r.Body)
	}
	if n := s.listTotal(t, "/transport-stops?status=inactive", tm); n != 1 {
		t.Errorf("inactive stops = %d, want 1", n)
	}
	if r := s.call("DELETE", one, tm, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("GET", one, tm, ""); r.Code != http.StatusNotFound {
		t.Errorf("GET deleted = %d", r.Code)
	}
	if r := s.call("POST", "/transport-stops", tm, body); r.Code != http.StatusCreated {
		t.Errorf("reuse a deleted stop's code = %d %s", r.Code, r.Body)
	}
	if n := s.auditRows(t, "transport_stop"); n < 4 {
		t.Errorf("audit rows = %d, want at least 4", n)
	}
}
