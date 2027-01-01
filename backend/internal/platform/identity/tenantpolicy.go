package identity

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authpolicy"
)

// effective is what the sign-in flows enforce for one institute: its stored policy (IAM-10), or the service's own
// Policy when the institute has not chosen. It is read inside the flow's transaction every time, so a change applies at once.
type effective struct {
	passwordLogin   bool
	maxFailedLogins int
	lockDuration    time.Duration
	sessionTTL      time.Duration
	idle            time.Duration // 0 = no idle limit
	mfaRoles        []string
}

func (s *Service) effective(ctx context.Context, tx pgx.Tx) (effective, error) {
	p, found, err := authpolicy.Stored(ctx, tx)
	if err != nil {
		return effective{}, err
	}
	if !found {
		return effective{passwordLogin: true, maxFailedLogins: s.policy.MaxFailedLogins, lockDuration: s.policy.LockDuration, sessionTTL: s.policy.RefreshTTL}, nil
	}
	return effective{passwordLogin: p.PasswordLogin, maxFailedLogins: p.MaxFailedLogins, lockDuration: p.LockDuration(),
		sessionTTL: p.SessionTTL(), idle: p.Idle(), mfaRoles: p.MFARequiredRoles}, nil
}

// holdsAnyRole reports whether the user holds a current assignment of one of the role codes.
func holdsAnyRole(ctx context.Context, tx pgx.Tx, userID string, codes []string) (bool, error) {
	if len(codes) == 0 {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_roles ur JOIN roles r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id
		WHERE ur.user_id = $1::uuid AND r.code = ANY($2::text[]) AND r.deleted_at IS NULL AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now()))`,
		userID, codes).Scan(&ok)
	return ok, err
}
