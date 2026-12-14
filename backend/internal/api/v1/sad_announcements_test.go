package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type configOut struct {
	Maintenance struct {
		Enabled bool    `json:"enabled"`
		Message string  `json:"message"`
		Eta     *string `json:"eta"`
	} `json:"maintenance"`
	Announcements []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"announcements"`
}

type noticeOut struct {
	ID string `json:"id"`
}

func inDays(n int) string {
	return time.Now().Add(time.Duration(n) * 24 * time.Hour).UTC().Format(time.RFC3339)
}

func notice(title string, ids ...string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = fmt.Sprintf("%q", id)
	}
	return fmt.Sprintf(`{"title":%q,"body":"Details","severity":"warning","endsAt":%q,"instituteIds":[%s]}`, title, inDays(2), strings.Join(q, ","))
}

func (s usersStack) titles(t *testing.T, host string) []string {
	t.Helper()
	rec := s.do(http.MethodGet, host, "/app-config", "", "")
	want(t, rec, http.StatusOK, "")
	var out []string
	for _, a := range decode[configOut](t, rec).Announcements {
		out = append(out, a.Title)
	}
	return out
}

// Permission matrix: only a signed-in platform user may manage notices and maintenance mode.
func TestAnnouncementAccessMatrix(t *testing.T) {
	s := newUsersStack(t)
	plat := s.platformToken(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	ops := []struct{ method, path, body string }{
		{http.MethodGet, "/platform/announcements", ""},
		{http.MethodPost, "/platform/announcements", notice("X")},
		{http.MethodDelete, "/platform/announcements/" + "00000000-0000-0000-0000-000000000000", ""},
		{http.MethodGet, "/platform/maintenance", ""},
		{http.MethodPut, "/platform/maintenance", `{"enabled":false}`},
	}
	for _, op := range ops {
		for name, host := range map[string]string{"console": console, "institute": alphaHost} {
			want(t, s.do(op.method, host, op.path, "", op.body), http.StatusUnauthorized, "unauthenticated") // anonymous
			// an institute Admin, even with every institute permission, is not a platform user
			want(t, s.do(op.method, host, op.path, admin, op.body), http.StatusUnauthorized, "unauthenticated")
			_ = name
		}
		if rec := s.do(op.method, console, op.path, plat, op.body); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Fatalf("%s %s refused a platform user: %d", op.method, op.path, rec.Code)
		}
	}
}

func TestNoticesTargetInstitutesAndExpire(t *testing.T) {
	s := newUsersStack(t)
	plat := s.platformToken(t)
	alpha, beta := s.tenant["alpha"], s.tenant["beta"]

	want(t, s.do(http.MethodPost, console, "/platform/announcements", plat, notice("For everyone")), http.StatusCreated, "")
	rec := s.do(http.MethodPost, console, "/platform/announcements", plat, notice("Alpha only", alpha))
	want(t, rec, http.StatusCreated, "")
	alphaNotice := decode[noticeOut](t, rec).ID
	if got := s.titles(t, alphaHost); len(got) != 2 {
		t.Fatalf("alpha sees %v", got)
	}
	if got := s.titles(t, betaHost); len(got) != 1 || got[0] != "For everyone" {
		t.Fatalf("beta must not see alpha's notice: %v", got)
	}
	_ = beta

	// validation
	want(t, s.do(http.MethodPost, console, "/platform/announcements", plat, `{"title":" ","body":"x","endsAt":"`+inDays(1)+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, console, "/platform/announcements", plat, `{"title":"t","body":"x","endsAt":"`+inDays(120)+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, console, "/platform/announcements", plat, `{"title":"t","body":"x","endsAt":"`+inDays(-1)+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, console, "/platform/announcements", plat, notice("Ghost", "11111111-1111-1111-1111-111111111111")), http.StatusBadRequest, "validation_failed")

	// an ended notice stops showing; a withdrawn one too
	if _, err := s.adm.Exec(bg, `UPDATE platform_announcements SET starts_at = now() - interval '2 day', ends_at = now() - interval '1 second' WHERE title = 'For everyone'`); err != nil {
		t.Fatal(err)
	}
	if got := s.titles(t, betaHost); len(got) != 0 {
		t.Fatalf("an ended notice is still shown: %v", got)
	}
	want(t, s.do(http.MethodDelete, console, "/platform/announcements/"+alphaNotice, plat, ""), http.StatusNoContent, "")
	want(t, s.do(http.MethodDelete, console, "/platform/announcements/"+alphaNotice, plat, ""), http.StatusNotFound, "")
	if got := s.titles(t, alphaHost); len(got) != 0 {
		t.Fatalf("a withdrawn notice is still shown: %v", got)
	}
	if n := s.countWhere(t, `SELECT count(*) FROM audit_log WHERE action IN ('sad_announcements.create','sad_announcements.delete') AND actor_type = 'platform_user'`); n != 3 {
		t.Fatalf("audit rows = %d, want 3", n)
	}
}

func TestMaintenanceBlocksWritesKeepsReads(t *testing.T) {
	s := newUsersStack(t)
	plat := s.platformToken(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	post := func(u string) int {
		return s.do(http.MethodPost, alphaHost, "/users", admin, fmt.Sprintf(`{"username":%q,"displayName":"N"}`, u)).Code
	}
	if c := post("before1"); c != http.StatusCreated {
		t.Fatalf("write before maintenance = %d", c)
	}

	eta := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	want(t, s.do(http.MethodPut, console, "/platform/maintenance", plat, `{"enabled":true,"message":"Database upgrade.","eta":"`+inDays(-1)+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPut, console, "/platform/maintenance", plat, `{"enabled":true,"message":"Database upgrade.","eta":"`+eta+`"}`), http.StatusOK, "")

	// writes are refused with a clear 503, reads still work
	rec := s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"during1","displayName":"N"}`)
	want(t, rec, http.StatusServiceUnavailable, "maintenance_mode")
	if !strings.Contains(rec.Body.String(), "Database upgrade.") || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("503 must carry the message and Retry-After: %v %s", rec.Header(), rec.Body)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/users", admin, ""), http.StatusOK, "")
	// an unauthenticated write is still a 401, not a 503
	want(t, s.do(http.MethodPost, alphaHost, "/users", "", `{}`), http.StatusUnauthorized, "")
	// sign-in keeps working, and the client can read the flag and ETA before and after signing in
	s.signIn(t, alphaHost, "admin", password)
	cfg := decode[configOut](t, s.do(http.MethodGet, alphaHost, "/app-config", "", ""))
	if !cfg.Maintenance.Enabled || cfg.Maintenance.Eta == nil || cfg.Maintenance.Message != "Database upgrade." {
		t.Fatalf("app-config = %+v", cfg.Maintenance)
	}
	// super admins are never locked out: they can still change things, including turning maintenance off
	want(t, s.do(http.MethodPost, console, "/platform/announcements", plat, notice("During")), http.StatusCreated, "")
	want(t, s.do(http.MethodGet, console, "/platform/maintenance", plat, ""), http.StatusOK, "")

	// fail closed: if the state cannot be read, writes are refused and reads still pass
	if _, err := s.adm.Exec(bg, `ALTER TABLE platform_maintenance RENAME TO platform_maintenance_x`); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"during2","displayName":"N"}`), http.StatusServiceUnavailable, "maintenance_mode")
	want(t, s.do(http.MethodGet, alphaHost, "/users", admin, ""), http.StatusOK, "")
	want(t, s.do(http.MethodGet, alphaHost, "/app-config", "", ""), http.StatusServiceUnavailable, "unavailable")
	if _, err := s.adm.Exec(bg, `ALTER TABLE platform_maintenance_x RENAME TO platform_maintenance`); err != nil {
		t.Fatal(err)
	}

	want(t, s.do(http.MethodPut, console, "/platform/maintenance", plat, `{"enabled":false}`), http.StatusOK, "")
	if c := post("after1"); c != http.StatusCreated {
		t.Fatalf("write after maintenance = %d", c)
	}
	var before, after string
	if err := s.adm.QueryRow(bg, `SELECT string_agg(COALESCE(before::text,'-'), '|' ORDER BY occurred_at), string_agg(COALESCE(after::text,'-'), '|' ORDER BY occurred_at) FROM audit_log WHERE action = 'sad_maintenance.set' AND actor_type = 'platform_user'`).Scan(&before, &after); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(after, `"enabled": true`) && !strings.Contains(after, `"enabled":true`) {
		t.Fatalf("maintenance changes must be audited: before=%s after=%s", before, after)
	}
}
