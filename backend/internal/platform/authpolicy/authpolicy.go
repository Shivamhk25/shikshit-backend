// Package authpolicy holds an institute's sign-in methods and session policy (IAM-10). The sign-in flows read it on
// every attempt (no cache), so a change applies at once. With no stored row the platform defaults apply.
package authpolicy

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Policy is one institute's sign-in policy.
type Policy struct {
	PasswordLogin      bool     `json:"passwordLogin"`
	GoogleLogin        bool     `json:"googleLogin"`
	GoogleDomains      []string `json:"googleDomains"`
	MFARequiredRoles   []string `json:"mfaRequiredRoles"`
	SessionDays        int      `json:"sessionDays"`
	IdleTimeoutMinutes *int     `json:"idleTimeoutMinutes"`
	MaxFailedLogins    int      `json:"maxFailedLogins"`
	LockMinutes        int      `json:"lockMinutes"`
}

// Defaults is the policy of an institute that has not chosen.
func Defaults() Policy {
	return Policy{PasswordLogin: true, GoogleDomains: []string{}, MFARequiredRoles: []string{}, SessionDays: 30, MaxFailedLogins: 5, LockMinutes: 15}
}

// SessionTTL is the lifetime of each refresh token.
func (p Policy) SessionTTL() time.Duration { return time.Duration(p.SessionDays) * 24 * time.Hour }

// LockDuration is how long an account stays locked.
func (p Policy) LockDuration() time.Duration { return time.Duration(p.LockMinutes) * time.Minute }

// Idle is the idle limit, or 0 for none.
func (p Policy) Idle() time.Duration {
	if p.IdleTimeoutMinutes == nil {
		return 0
	}
	return time.Duration(*p.IdleTimeoutMinutes) * time.Minute
}

// Load reads the policy of the institute bound to tx (the defaults when none is stored).
func Load(ctx context.Context, tx pgx.Tx) (Policy, error) {
	p, _, err := Stored(ctx, tx)
	return p, err
}

// Stored is Load that also says whether the institute has stored a policy.
func Stored(ctx context.Context, tx pgx.Tx) (Policy, bool, error) {
	p := Defaults()
	err := tx.QueryRow(ctx, `
		SELECT password_login_enabled, google_login_enabled, google_allowed_domains, mfa_required_roles, session_days,
		       idle_timeout_minutes, max_failed_logins, lock_minutes
		FROM tenant_auth_settings WHERE tenant_id = app_current_tenant()`).
		Scan(&p.PasswordLogin, &p.GoogleLogin, &p.GoogleDomains, &p.MFARequiredRoles, &p.SessionDays, &p.IdleTimeoutMinutes, &p.MaxFailedLogins, &p.LockMinutes)
	if errors.Is(err, pgx.ErrNoRows) {
		return Defaults(), false, nil
	}
	return p, err == nil, err
}

// GoogleEmailAllowed reports whether an email may sign in with Google under this policy: Google must be on, and with a
// non-empty allow-list the domain must be on it. An empty allow-list allows no one, so turning Google on without
// naming a domain cannot open sign-in to every Google account.
func (p Policy) GoogleEmailAllowed(email string) bool {
	if !p.GoogleLogin {
		return false
	}
	at := strings.LastIndex(email, "@")
	if at < 1 || at == len(email)-1 {
		return false
	}
	domain := strings.ToLower(email[at+1:])
	for _, d := range p.GoogleDomains {
		if d == domain {
			return true
		}
	}
	return false
}
