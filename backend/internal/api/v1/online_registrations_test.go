package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestOnlineRegistrationsFollowThePermissionMatrix: Admin and Registrar read and change status, Principal and
// Accountant read only (403 on the change), Teacher and a user with no role are refused, anonymous is 401. No route
// creates or deletes a registration. Reads are audited under the reader; a status change stores ids and status only.
func TestOnlineRegistrationsFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	boss, registrar := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken
	principal, accountant := s.signIn(t, "pria").AccessToken, s.signIn(t, "acct").AccessToken
	teacher, nobody := s.signIn(t, "tina").AccessToken, s.signIn(t, "nobody").AccessToken
	mk := func(path, body string) string {
		rec := s.call("POST", path, boss, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	year := mk("/academic-years", `{"code":"Y","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO online_registrations (tenant_id, first_name, last_name, date_of_birth, guardian_name, guardian_phone, class_id, year_id, consent_given, consent_at)
		VALUES ($1, 'Asha', 'Rao', '2018-06-01', 'Meera Rao', '9876543210', $2, $3, true, now()) RETURNING id::text`, s.tenantID, class, year).Scan(&id); err != nil {
		t.Fatal(err)
	}
	status := `{"status":"under_review"}`

	reads := 0
	for name, tok := range map[string]string{"admin": boss, "registrar": registrar, "principal": principal, "accountant": accountant} {
		for _, p := range []string{"/online-registrations", "/online-registrations/" + id} {
			reads++
			rec := s.call("GET", p, tok, "")
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"reference":"OLR-000001"`) || !strings.Contains(rec.Body.String(), `"className":"Class 5"`) || !strings.Contains(rec.Body.String(), `"consentGiven":true`) {
				t.Errorf("%s GET %s = %d %s", name, p, rec.Code, rec.Body)
			}
		}
	}
	for name, tok := range map[string]string{"principal": principal, "accountant": accountant, "teacher": teacher, "nobody": nobody} {
		if rec := s.call("PUT", "/online-registrations/"+id+"/status", tok, status); rec.Code != http.StatusForbidden {
			t.Errorf("%s PUT status = %d, want 403", name, rec.Code)
		}
	}
	for name, tok := range map[string]string{"teacher": teacher, "nobody": nobody} {
		for _, p := range []string{"/online-registrations", "/online-registrations/" + id} {
			if rec := s.call("GET", p, tok, ""); rec.Code != http.StatusForbidden {
				t.Errorf("%s GET %s = %d, want 403", name, p, rec.Code)
			}
		}
	}
	if rec := s.call("GET", "/online-registrations", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", rec.Code)
	}
	if rec := s.call("PUT", "/online-registrations/"+id+"/status", registrar, status); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"under_review"`) {
		t.Errorf("registrar status = %d %s", rec.Code, rec.Body)
	}
	if rec := s.call("PUT", "/online-registrations/"+id+"/status", boss, `{"status":"gone"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad status = %d", rec.Code)
	}
	if rec := s.call("PUT", "/online-registrations/00000000-0000-0000-0000-000000000001/status", boss, status); rec.Code != http.StatusNotFound {
		t.Errorf("unknown id = %d", rec.Code)
	}
	// nobody can create or delete over HTTP, not even the Admin
	for _, c := range [][2]string{{"POST", "/online-registrations"}, {"DELETE", "/online-registrations/" + id}, {"PUT", "/online-registrations/" + id}} {
		if rec := s.call(c[0], c[1], boss, `{}`); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 404 or 405", c[0], c[1], rec.Code)
		}
	}
	for q, want := range map[string]int{"sort=password": 400, "status=weird": 400, "classId=notauuid": 400, "pageSize=1000": 400, "status=under_review": 200} {
		if rec := s.call("GET", "/online-registrations?"+q, boss, ""); rec.Code != want {
			t.Errorf("GET ?%s = %d, want %d", q, rec.Code, want)
		}
	}
	var audited int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action IN ('online_registrations.view', 'online_registrations.list')
		AND actor_id IN (SELECT id FROM users WHERE username IN ('boss', 'clerk', 'pria', 'acct'))`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited < reads {
		t.Errorf("audited reads = %d, want at least %d", audited, reads)
	}
	// Every read also reaches data_access_log: user, resource, record id; no personal values and no search text.
	if rec := s.call("GET", "/online-registrations?q=Meera", boss, ""); rec.Code != 200 {
		t.Fatalf("search = %d", rec.Code)
	}
	var lists, views, bad int
	var dump string
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE resource_id IS NULL), count(*) FILTER (WHERE resource_id = $1),
			count(*) FILTER (WHERE user_id IS NULL OR resource_type <> 'online_registration'),
			coalesce(string_agg(row_to_json(d)::text, ' '), '')
		FROM data_access_log d WHERE resource_type = 'online_registration'`, id).Scan(&lists, &views, &bad, &dump); err != nil {
		t.Fatal(err)
	}
	if lists < reads/2+1 || views < reads/2 || bad != 0 {
		t.Errorf("data_access_log rows: lists=%d views=%d bad=%d, reads=%d", lists, views, bad, reads)
	}
	for _, pii := range []string{"Asha", "Rao", "Meera", "9876543210", "2018-06-01"} {
		if strings.Contains(dump, pii) {
			t.Errorf("data_access_log holds %q", pii)
		}
	}
	var trail string
	if err := s.adm.QueryRow(bg, `SELECT coalesce(string_agg(coalesce(before::text, '') || coalesce(after::text, ''), ' '), '') FROM audit_log WHERE resource_type = 'online_registration'`).Scan(&trail); err != nil {
		t.Fatal(err)
	}
	for _, pii := range []string{"Asha", "Rao", "Meera", "9876543210"} {
		if strings.Contains(trail, pii) {
			t.Errorf("audit trail holds %q", pii)
		}
	}
}

// TestOnlineRegistrationsOfAnotherInstituteAreInvisible, and a grant narrowed to a class section is refused.
func TestOnlineRegistrationsAreTenantWideOnly(t *testing.T) {
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	var otherTenant, oc, oy, otherID string
	for _, q := range []struct {
		sql string
		dst *string
	}{
		{`INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`, &otherTenant},
	} {
		if err := s.adm.QueryRow(bg, q.sql).Scan(q.dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'V', 'Class 5') RETURNING id::text`, otherTenant).Scan(&oc); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'Y', '2026-27', '2026-04-01', '2027-03-31') RETURNING id::text`, otherTenant).Scan(&oy); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO online_registrations (tenant_id, first_name, date_of_birth, guardian_name, guardian_phone, class_id, year_id, consent_given, consent_at)
		VALUES ($1, 'Other Child', '2018-01-01', 'G', '9000000000', $2, $3, true, now()) RETURNING id::text`, otherTenant, oc, oy).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	if rec := s.call("GET", "/online-registrations", boss, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":0`) || strings.Contains(rec.Body.String(), "Other Child") {
		t.Errorf("list shows another institute: %d %s", rec.Code, rec.Body)
	}
	if rec := s.call("GET", "/online-registrations/"+otherID, boss, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get another institute's = %d", rec.Code)
	}
	if rec := s.call("PUT", "/online-registrations/"+otherID+"/status", boss, `{"status":"accepted"}`); rec.Code != http.StatusNotFound {
		t.Errorf("change another institute's = %d", rec.Code)
	}

	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
		SELECT tenant_id, id, 'adm.online_registrations.view', 'class_section' FROM roles WHERE code = 'teacher' AND tenant_id = $1`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET access_version = access_version + 1 WHERE tenant_id = $1`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	teacher := s.signIn(t, "tina").AccessToken
	for _, p := range []string{"/online-registrations", fmt.Sprintf("/online-registrations/%s", otherID)} {
		if rec := s.call("GET", p, teacher, ""); rec.Code != http.StatusForbidden {
			t.Errorf("narrow grant GET %s = %d, want 403", p, rec.Code)
		}
	}
}
