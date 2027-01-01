package apiv1_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/signin"
)

type policyOut struct {
	PasswordLogin      bool     `json:"passwordLogin"`
	GoogleLogin        bool     `json:"googleLogin"`
	GoogleDomains      []string `json:"googleDomains"`
	MfaRequiredRoles   []string `json:"mfaRequiredRoles"`
	SessionDays        int      `json:"sessionDays"`
	IdleTimeoutMinutes *int     `json:"idleTimeoutMinutes"`
	MaxFailedLogins    int      `json:"maxFailedLogins"`
	LockMinutes        int      `json:"lockMinutes"`
}

// policyBody builds a PUT body; tweak replaces one `"key":value` pair of the default body.
func policyBody(tweaks ...string) string {
	parts := map[string]string{
		"passwordLogin": "true", "googleLogin": "false", "googleDomains": "[]", "mfaRequiredRoles": "[]",
		"sessionDays": "30", "idleTimeoutMinutes": "null", "maxFailedLogins": "5", "lockMinutes": "15",
	}
	for i := 0; i+1 < len(tweaks); i += 2 {
		parts[tweaks[i]] = tweaks[i+1]
	}
	var b []string
	for k, v := range parts {
		b = append(b, `"`+k+`":`+v)
	}
	return "{" + strings.Join(b, ",") + "}"
}

func TestSignInPolicyDefaultsSaveAndAudit(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)

	rec := s.do(http.MethodGet, alphaHost, "/institute/sign-in-policy", admin, "")
	want(t, rec, http.StatusOK, "")
	d := decode[policyOut](t, rec)
	if !d.PasswordLogin || d.GoogleLogin || d.SessionDays != 30 || d.MaxFailedLogins != 5 || d.LockMinutes != 15 || d.IdleTimeoutMinutes != nil {
		t.Fatalf("defaults = %+v", d)
	}

	rec = s.do(http.MethodPut, alphaHost, "/institute/sign-in-policy", admin,
		policyBody("googleLogin", "true", "googleDomains", `[" School.EDU.in ","school.edu.in","b.org"]`, "idleTimeoutMinutes", "60", "sessionDays", "7"))
	want(t, rec, http.StatusOK, "")
	got := decode[policyOut](t, rec)
	if strings.Join(got.GoogleDomains, ",") != "b.org,school.edu.in" || got.SessionDays != 7 || got.IdleTimeoutMinutes == nil || *got.IdleTimeoutMinutes != 60 {
		t.Fatalf("saved = %+v", got)
	}
	if again := decode[policyOut](t, s.do(http.MethodGet, alphaHost, "/institute/sign-in-policy", admin, "")); again.SessionDays != 7 {
		t.Fatalf("not stored: %+v", again)
	}

	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'signin_policy.update' AND before IS NOT NULL AND after::text LIKE '%school.edu.in%'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows = %d, %v", n, err)
	}

	// The other institute keeps the defaults (row-level security, and its own row).
	beta := s.signIn(t, betaHost, "betaadmin", password)
	if b := decode[policyOut](t, s.do(http.MethodGet, betaHost, "/institute/sign-in-policy", beta, "")); b.SessionDays != 30 || b.GoogleLogin {
		t.Fatalf("beta changed: %+v", b)
	}
	var visible int
	if err := s.app.QueryRow(bg, `SELECT count(*) FROM tenant_auth_settings`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("a session with no institute sees %d rows, %v", visible, err)
	}
}

func TestSignInPolicyRules(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	put := func(body string) string {
		rec := s.do(http.MethodPut, alphaHost, "/institute/sign-in-policy", admin, body)
		want(t, rec, http.StatusBadRequest, "validation_failed")
		return rec.Body.String()
	}
	// An admin cannot switch off every way in: password off needs Google on and working (not built yet).
	if b := put(policyBody("passwordLogin", "false")); !strings.Contains(b, "no_sign_in_method") {
		t.Fatalf("body = %s", b)
	}
	if b := put(policyBody("passwordLogin", "false", "googleLogin", "true", "googleDomains", `["a.org"]`)); !strings.Contains(b, "no_sign_in_method") {
		t.Fatalf("google not built, password off must stay refused: %s", b)
	}
	// Google on with no domain would allow every account.
	put(policyBody("googleLogin", "true"))
	for _, bad := range [][]string{
		{"googleDomains", `["not a domain"]`}, {"googleDomains", `["nodot"]`},
		{"sessionDays", "0"}, {"sessionDays", "91"}, {"maxFailedLogins", "2"}, {"lockMinutes", "0"}, {"idleTimeoutMinutes", "1"},
		{"mfaRequiredRoles", `["no_such_role"]`},
	} {
		put(policyBody(bad...))
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM tenant_auth_settings`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused change stored %d rows, %v", n, err)
	}

	// Permission: only iam.sign_in.*; the user manager and a plain user are refused, read and write.
	for _, u := range []string{"manager", "plain"} {
		tok := s.signIn(t, alphaHost, u, password)
		want(t, s.do(http.MethodGet, alphaHost, "/institute/sign-in-policy", tok, ""), http.StatusForbidden, "permission_denied")
		want(t, s.do(http.MethodPut, alphaHost, "/institute/sign-in-policy", tok, policyBody()), http.StatusForbidden, "permission_denied")
	}
	want(t, s.do(http.MethodGet, alphaHost, "/institute/sign-in-policy", "", ""), http.StatusUnauthorized, "")
}

func TestSignInPolicyIsEnforcedAtSignIn(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	save := func(body string) {
		t.Helper()
		want(t, s.do(http.MethodPut, alphaHost, "/institute/sign-in-policy", admin, body), http.StatusOK, "")
	}

	// Lock threshold and length come from the institute: 3 failures lock "plain".
	save(policyBody("maxFailedLogins", "3", "lockMinutes", "30"))
	for i := 0; i < 3; i++ {
		want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("plain", "wrong-password-1")), http.StatusUnauthorized, "invalid_credentials")
	}
	want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("plain", password)), http.StatusLocked, "account_locked")
	var mins float64
	if err := s.adm.QueryRow(bg, `SELECT extract(epoch FROM locked_until - now()) / 60 FROM users WHERE username = 'plain'`).Scan(&mins); err != nil || mins < 28 || mins > 30 {
		t.Fatalf("locked for %.1f minutes, %v", mins, err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET locked_until = NULL, failed_login_count = 0`); err != nil {
		t.Fatal(err)
	}

	// Session length: new sessions last 7 days.
	save(policyBody("sessionDays", "7"))
	s.signIn(t, alphaHost, "plain", password)
	var days float64
	if err := s.adm.QueryRow(bg, `SELECT extract(epoch FROM s.expires_at - s.created_at) / 86400 FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE u.username = 'plain' ORDER BY s.created_at DESC LIMIT 1`).Scan(&days); err != nil || days < 6.99 || days > 7.01 {
		t.Fatalf("session lasts %.2f days, %v", days, err)
	}

	// Idle timeout: a session unused for more than 10 minutes cannot refresh; a fresh one can.
	save(policyBody("idleTimeoutMinutes", "10"))
	rec := s.do(http.MethodPost, alphaHost, "/auth/login", "", login("plain", password))
	want(t, rec, http.StatusOK, "")
	tok := decode[tokenBody](t, rec)
	want(t, s.do(http.MethodPost, alphaHost, "/auth/refresh", "", `{"refreshToken":"`+tok.RefreshToken+`"}`), http.StatusOK, "")
	rec = s.do(http.MethodPost, alphaHost, "/auth/login", "", login("plain", password))
	tok = decode[tokenBody](t, rec)
	if _, err := s.adm.Exec(bg, `UPDATE sessions SET last_used_at = now() - interval '11 minutes' WHERE revoked_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/auth/refresh", "", `{"refreshToken":"`+tok.RefreshToken+`"}`), http.StatusUnauthorized, "")

	// Two-step sign-in is required for the listed role ("user_manager" = manager) and nobody else.
	save(policyBody("mfaRequiredRoles", `["user_manager"]`))
	s.challenge(t, alphaHost, "manager")
	s.signIn(t, alphaHost, "plain", password)

	// Password sign-in off (only possible with Google available): refused like a wrong password. Simulated by
	// writing the row directly, because the API refuses it while Google sign-in is not built.
	if _, err := s.adm.Exec(bg, `UPDATE tenant_auth_settings SET password_login_enabled = false`); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("plain", password)), http.StatusUnauthorized, "invalid_credentials")
	// The other institute is not affected.
	s.signIn(t, betaHost, "betaadmin", password)
}

func TestPasswordCanBeTurnedOffOnceGoogleWorks(t *testing.T) {
	signin.GoogleSignInBuilt = true
	t.Cleanup(func() { signin.GoogleSignInBuilt = false })
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	want(t, s.do(http.MethodPut, alphaHost, "/institute/sign-in-policy", admin, policyBody("passwordLogin", "false")), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPut, alphaHost, "/institute/sign-in-policy", admin, policyBody("passwordLogin", "false", "googleLogin", "true", "googleDomains", `["a.org"]`)), http.StatusOK, "")
}
