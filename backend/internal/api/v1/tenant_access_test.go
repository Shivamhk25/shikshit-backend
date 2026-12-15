package apiv1_test

import (
	"net/http"
	"testing"
)

type instRef struct{ Code, Name string }

type instList struct {
	Current instRef   `json:"current"`
	Items   []instRef `json:"items"`
}

type switchOut struct {
	Institute instRef   `json:"institute"`
	Tokens    tokenBody `json:"tokens"`
}

// link writes one side of a link (as the institute's own row), straight into the database.
func (s usersStack) link(t *testing.T, tenant, user, targetTenant, targetUser string) {
	t.Helper()
	if _, err := s.adm.Exec(bg, `INSERT INTO user_tenant_access (tenant_id, user_id, target_tenant_id, target_user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)`, s.tenant[tenant], s.ids[user], s.tenant[targetTenant], s.ids[targetUser]); err != nil {
		t.Fatal(err)
	}
}

// multiStack has "plain" in alpha linked both ways to "bplain" in beta.
func multiStack(t *testing.T) usersStack {
	t.Helper()
	s := newUsersStack(t)
	s.addPerson(t, s.tenant["beta"], "bplain", "B Plain", "active", "")
	s.link(t, "alpha", "plain", "beta", "bplain")
	s.link(t, "beta", "bplain", "alpha", "plain")
	return s
}

func TestSwitchInstituteOpensSessionInTargetOnly(t *testing.T) {
	s := multiStack(t)
	alpha := s.signIn(t, alphaHost, "plain", password)

	rec := s.do(http.MethodGet, alphaHost, "/me/institutes", alpha, "")
	want(t, rec, http.StatusOK, "")
	if l := decode[instList](t, rec); l.Current.Code != "alpha" || len(l.Items) != 1 || l.Items[0].Code != "beta" {
		t.Fatalf("list = %+v", l)
	}

	rec = s.do(http.MethodPost, alphaHost, "/me/institutes/switch", alpha, `{"institute":"beta"}`)
	want(t, rec, http.StatusOK, "")
	out := decode[switchOut](t, rec)
	if out.Institute.Code != "beta" || out.Tokens.AccessToken == "" || out.Tokens.RefreshToken == "" {
		t.Fatalf("switch = %s", rec.Body)
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("a switch must not set a cookie: %q", rec.Header().Get("Set-Cookie"))
	}
	beta := out.Tokens.AccessToken

	// the new token is the beta account's: valid on beta only, and it sees its way back, not alpha's links
	rec = s.do(http.MethodGet, betaHost, "/me/institutes", beta, "")
	want(t, rec, http.StatusOK, "")
	if l := decode[instList](t, rec); l.Current.Code != "beta" || len(l.Items) != 1 || l.Items[0].Code != "alpha" {
		t.Fatalf("beta list = %+v", l)
	}
	// cross-tenant negatives: neither token works on the other host
	want(t, s.do(http.MethodGet, alphaHost, "/me/institutes", beta, ""), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodGet, betaHost, "/me/institutes", alpha, ""), http.StatusUnauthorized, "")
	// the refresh token belongs to beta too
	want(t, s.do(http.MethodPost, alphaHost, "/auth/refresh", "", `{"refreshToken":"`+out.Tokens.RefreshToken+`"}`), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodPost, betaHost, "/auth/refresh", "", `{"refreshToken":"`+out.Tokens.RefreshToken+`"}`), http.StatusOK, "")
	// the alpha session is untouched
	want(t, s.do(http.MethodGet, alphaHost, "/me/institutes", alpha, ""), http.StatusOK, "")

	// both institutes audited it, each under its own account
	for _, c := range []struct{ tenant, action, user string }{{"alpha", "iam.tenant_access.switch_out", "plain"}, {"beta", "iam.tenant_access.switch_in", "bplain"}} {
		if n := s.countWhere(t, `SELECT count(*) FROM audit_log WHERE tenant_id = $1::uuid AND action = $2 AND actor_id = $3::uuid`, s.tenant[c.tenant], c.action, s.ids[c.user]); n != 1 {
			t.Fatalf("%s audit rows in %s = %d", c.action, c.tenant, n)
		}
	}
	if n := s.countWhere(t, `SELECT count(*) FROM sessions WHERE tenant_id = $1::uuid AND user_id = $2::uuid`, s.tenant["beta"], s.ids["bplain"]); n != 2 {
		t.Fatalf("beta sessions = %d (switch + refresh)", n)
	}
}

// Anything but a live link held by both institutes is the same 403, so institute codes cannot be probed.
func TestSwitchInstituteRefusals(t *testing.T) {
	s := multiStack(t)
	// admin has a one-sided link: alpha holds it, beta does not
	s.addPerson(t, s.tenant["beta"], "badmin2", "B Admin", "active", "")
	s.link(t, "alpha", "admin", "beta", "badmin2")

	plain := s.signIn(t, alphaHost, "plain", password)
	admin := s.signIn(t, alphaHost, "admin", password)
	manager := s.signIn(t, alphaHost, "manager", password) // no link at all

	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", "", `{"institute":"beta"}`), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodGet, alphaHost, "/me/institutes", "", ""), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{}`), http.StatusBadRequest, "")
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"nowhere"}`), http.StatusForbidden, "institute_not_linked")
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"alpha"}`), http.StatusForbidden, "institute_not_linked") // the current one
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", manager, `{"institute":"beta"}`), http.StatusForbidden, "institute_not_linked")
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", admin, `{"institute":"beta"}`), http.StatusForbidden, "institute_not_linked")
	if l := decode[instList](t, s.do(http.MethodGet, alphaHost, "/me/institutes", manager, "")); len(l.Items) != 0 {
		t.Fatalf("a user with no links sees %+v", l.Items)
	}

	// revoked on either side
	for _, side := range []string{"alpha", "beta"} {
		if _, err := s.adm.Exec(bg, `UPDATE user_tenant_access SET revoked_at = now() WHERE tenant_id = $1::uuid AND user_id = ANY($2::uuid[])`, s.tenant[side], []string{s.ids["plain"], s.ids["bplain"]}); err != nil {
			t.Fatal(err)
		}
		want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"beta"}`), http.StatusForbidden, "institute_not_linked")
		if _, err := s.adm.Exec(bg, `UPDATE user_tenant_access SET revoked_at = NULL`); err != nil {
			t.Fatal(err)
		}
	}
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"beta"}`), http.StatusOK, "")
	if n := s.countWhere(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'iam.tenant_access.%'`); n != 2 {
		t.Fatalf("refused switches must leave no switch audit rows, got %d total for one success", n)
	}
}

func TestSwitchInstituteTargetStates(t *testing.T) {
	cases := []struct {
		name, sql string
		status    int
		code      string
	}{
		{"suspended institute", `UPDATE tenants SET status = 'suspended' WHERE code = 'beta'`, http.StatusForbidden, "institute_unavailable"},
		{"archived institute", `UPDATE tenants SET status = 'archived' WHERE code = 'beta'`, http.StatusForbidden, "institute_unavailable"},
		{"disabled account", `UPDATE users SET status = 'disabled' WHERE username = 'bplain'`, http.StatusForbidden, "institute_unavailable"},
		{"deleted account", `UPDATE users SET deleted_at = now() WHERE username = 'bplain'`, http.StatusForbidden, "institute_unavailable"},
		{"two-step sign-in on", `UPDATE users SET mfa_enabled = true WHERE username = 'bplain'`, http.StatusConflict, "sign_in_required"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := multiStack(t)
			plain := s.signIn(t, alphaHost, "plain", password)
			if _, err := s.adm.Exec(bg, c.sql); err != nil {
				t.Fatal(err)
			}
			want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"beta"}`), c.status, c.code)
			if n := s.countWhere(t, `SELECT count(*) FROM sessions WHERE tenant_id = $1::uuid AND user_id = $2::uuid`, s.tenant["beta"], s.ids["bplain"]); n != 0 {
				t.Fatalf("a refused switch opened %d sessions", n)
			}
		})
	}
}

// Admins that must use two-step sign-in cannot skip it by switching.
func TestSwitchInstituteKeepsAdminTwoStep(t *testing.T) {
	s := newUsersStackMFA(t, true)
	s.addPerson(t, s.tenant["beta"], "bplain", "B Plain", "active", "")
	s.link(t, "alpha", "plain", "beta", "bplain")
	s.link(t, "beta", "bplain", "alpha", "plain")
	plain := s.signIn(t, alphaHost, "plain", password)
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"beta"}`), http.StatusOK, "")
	s.grantAdmin(t, s.ids["bplain"])
	want(t, s.do(http.MethodPost, alphaHost, "/me/institutes/switch", plain, `{"institute":"beta"}`), http.StatusConflict, "sign_in_required")
}

// Row-level security: a link row is visible only inside the institute that holds it.
func TestUserTenantAccessIsTenantScoped(t *testing.T) {
	s := multiStack(t)
	for _, c := range []struct{ tenant, other string }{{"alpha", "beta"}, {"beta", "alpha"}} {
		if n := s.countWhere(t, `SELECT count(*) FROM user_tenant_access`); n != 2 {
			t.Fatalf("admin sees %d rows", n)
		}
		tx, err := s.app.Begin(bg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(bg, `SELECT set_config('app.tenant_id', $1, true), set_config('app.actor_tier', 'tenant', true)`, s.tenant[c.tenant]); err != nil {
			t.Fatal(err)
		}
		var own, foreign int
		if err := tx.QueryRow(bg, `SELECT count(*) FILTER (WHERE tenant_id = $1::uuid), count(*) FILTER (WHERE tenant_id = $2::uuid) FROM user_tenant_access`, s.tenant[c.tenant], s.tenant[c.other]).Scan(&own, &foreign); err != nil {
			t.Fatal(err)
		}
		_ = tx.Rollback(bg)
		if own != 1 || foreign != 0 {
			t.Fatalf("%s sees own=%d foreign=%d", c.tenant, own, foreign)
		}
	}
}
