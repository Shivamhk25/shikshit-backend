// Package signin implements the institute's sign-in methods and session policy (IAM-10).
//
// Rules enforced here (each has a test):
//   - a change is checked as a whole: lock, session and idle limits stay inside fixed ranges; allowed Google domains are
//     valid, lower-case and unique; the roles that must use two-step sign-in exist in the institute;
//   - Google sign-in cannot be turned on without at least one allowed domain;
//   - password sign-in cannot be turned off unless Google sign-in is on and works, so an institute cannot lock itself
//     out (Google sign-in is not built yet, so today password sign-in cannot be turned off: GoogleSignInBuilt);
//   - every change is audited with the before and after policy.
//
// Enforcement lives in the sign-in flows (internal/platform/identity), which read the policy through authpolicy.
package signin

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authpolicy"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// GoogleSignInBuilt says whether the Google sign-in endpoints exist. While false, password sign-in cannot be disabled.
var GoogleSignInBuilt = false

var domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// Service reads and writes the policy.
type Service struct{ DB tenancy.Beginner }

// Get returns the institute's policy (the defaults when it has not chosen).
func (s Service) Get(ctx context.Context) (authpolicy.Policy, error) {
	var out authpolicy.Policy
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = authpolicy.Load(ctx, tx)
		return err
	})
	return out, err
}

// Set replaces the policy.
func (s Service) Set(ctx context.Context, a audit.Actor, in authpolicy.Policy) (authpolicy.Policy, error) {
	var out authpolicy.Policy
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var errs crud.FieldErrors
		in.GoogleDomains = normaliseDomains(in.GoogleDomains, &errs)
		in.MFARequiredRoles = normaliseRoles(in.MFARequiredRoles, &errs)
		errs.Range("sessionDays", "Session length", in.SessionDays, 1, 90)
		errs.Range("maxFailedLogins", "Failed sign-ins before a lock", in.MaxFailedLogins, 3, 20)
		errs.Range("lockMinutes", "Lock time", in.LockMinutes, 1, 1440)
		if in.IdleTimeoutMinutes != nil {
			errs.Range("idleTimeoutMinutes", "Idle timeout", *in.IdleTimeoutMinutes, 5, 43200)
		}
		if in.GoogleLogin && len(in.GoogleDomains) == 0 {
			errs.Add("googleDomains", "required", "Name at least one allowed email domain to turn on Google sign-in.")
		}
		if !in.PasswordLogin && !(in.GoogleLogin && GoogleSignInBuilt) {
			errs.Add("passwordLogin", "no_sign_in_method", "Password sign-in cannot be turned off unless Google sign-in is on and available, or no one could sign in.")
		}
		if len(in.MFARequiredRoles) > 0 {
			var known []string
			rows, err := tx.Query(ctx, `SELECT code FROM roles WHERE deleted_at IS NULL AND code = ANY($1::text[])`, in.MFARequiredRoles)
			if err != nil {
				return err
			}
			for rows.Next() {
				var c string
				if err := rows.Scan(&c); err != nil {
					rows.Close()
					return err
				}
				known = append(known, c)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if len(known) != len(in.MFARequiredRoles) {
				errs.Add("mfaRequiredRoles", "unknown_role", "One of the roles does not exist in this institute.")
			}
		}
		if err := errs.OrNil(); err != nil {
			return err
		}
		before, err := authpolicy.Load(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO tenant_auth_settings (tenant_id, password_login_enabled, google_login_enabled, google_allowed_domains, mfa_required_roles,
				session_days, idle_timeout_minutes, max_failed_logins, lock_minutes, updated_by, updated_at)
			VALUES (app_current_tenant(), $1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, '')::uuid, now())
			ON CONFLICT (tenant_id) DO UPDATE SET password_login_enabled = $1, google_login_enabled = $2, google_allowed_domains = $3,
				mfa_required_roles = $4, session_days = $5, idle_timeout_minutes = $6, max_failed_logins = $7, lock_minutes = $8,
				updated_by = NULLIF($9, '')::uuid, updated_at = now()`,
			in.PasswordLogin, in.GoogleLogin, in.GoogleDomains, in.MFARequiredRoles, in.SessionDays, in.IdleTimeoutMinutes,
			in.MaxFailedLogins, in.LockMinutes, a.UserID)
		if err != nil {
			return err
		}
		out = in
		return audit.Record(ctx, tx, a, audit.Entry{Action: "signin_policy.update", ResourceType: "institute", Before: before, After: out})
	})
	return out, err
}

func normaliseDomains(in []string, errs *crud.FieldErrors) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, d := range in {
		d = strings.ToLower(strings.TrimSpace(d))
		if !domainRe.MatchString(d) {
			errs.Add("googleDomains", "invalid", "Each domain must look like school.edu.in.")
			return out
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if len(out) > 20 {
		errs.Add("googleDomains", "too_many", "At most 20 domains.")
	}
	sort.Strings(out)
	return out
}

func normaliseRoles(in []string, errs *crud.FieldErrors) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, r := range in {
		r = strings.TrimSpace(r)
		if r != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	if len(out) > 30 {
		errs.Add("mfaRequiredRoles", "too_many", "At most 30 roles.")
	}
	sort.Strings(out)
	return out
}
