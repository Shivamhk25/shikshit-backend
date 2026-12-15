package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Errors of a multi-institute switch (IAM-08).
var (
	// ErrNotLinked covers an unknown institute code and a link that is missing, revoked or not held by both
	// institutes. One error for all of them, so codes cannot be probed.
	ErrNotLinked = errors.New("identity: institute not linked")
	// ErrInstituteUnavailable means the target institute is suspended or archived, or the account there is not active.
	ErrInstituteUnavailable = errors.New("identity: institute unavailable")
	// ErrSignInRequired means the target account needs a second sign-in step, which a switch cannot give.
	ErrSignInRequired = errors.New("identity: sign in to that institute directly")
)

// Institute is the public face of an institute.
type Institute struct{ Code, Name string }

// MyInstitutes returns the institute bound to ctx and the institutes the user has a link to, by name. The links are
// read inside the current institute's row-level-security context, so they are only this user's own.
func (s *Service) MyInstitutes(ctx context.Context, userID string) (Institute, []Institute, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Institute{}, nil, tenancy.ErrNoTenant
	}
	items := []Institute{}
	err := tenancy.WithTenantTx(ctx, s.db, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.code::text, p.name
			FROM user_tenant_access a CROSS JOIN LATERAL tenant_public(a.target_tenant_id) p
			WHERE a.user_id = $1::uuid AND a.revoked_at IS NULL AND p.status NOT IN ('suspended', 'archived')
			ORDER BY p.name, p.code`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var i Institute
			if err := rows.Scan(&i.Code, &i.Name); err != nil {
				return err
			}
			items = append(items, i)
		}
		return rows.Err()
	})
	return Institute{Code: t.Code, Name: t.Name}, items, err
}

// SwitchInstitute opens a new session for the user's account in the institute with the given code. The session is
// bound to that institute only. Both institutes must hold the link, the target institute must be open and its
// account active, and a switch never skips a second sign-in step the target account needs. Both audit trails record
// the switch. The caller's session in the current institute is left as it is.
func (s *Service) SwitchInstitute(ctx context.Context, actor audit.Actor, userID, code string, c Client) (Institute, Tokens, error) {
	from, ok := tenancy.FromContext(ctx)
	if !ok {
		return Institute{}, Tokens{}, tenancy.ErrNoTenant
	}
	code = strings.TrimSpace(code)

	// 1. This institute's side of the link.
	var (
		target     Institute
		targetID   string
		targetUser string
		status     string
	)
	err := tenancy.WithTenantTx(ctx, s.db, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT p.id::text, p.code::text, p.name, p.status, a.target_user_id::text
			FROM user_tenant_access a CROSS JOIN LATERAL tenant_public(a.target_tenant_id) p
			WHERE a.user_id = $1::uuid AND a.revoked_at IS NULL AND p.code = $2::citext`, userID, code).
			Scan(&targetID, &target.Code, &target.Name, &status, &targetUser)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Institute{}, Tokens{}, ErrNotLinked
	}
	if err != nil {
		return Institute{}, Tokens{}, err
	}
	if status == "suspended" || status == "archived" {
		return Institute{}, Tokens{}, ErrInstituteUnavailable
	}

	// 2. The target institute's side, in the target's own context: the mirror link, the account, then the session.
	var out Tokens
	var failure error
	toCtx := tenancy.WithTenant(ctx, tenancy.Tenant{ID: targetID, Code: target.Code, Name: target.Name, Status: status})
	err = tenancy.WithTx(toCtx, s.db, targetID, tenancy.TierTenant, func(ctx context.Context, tx pgx.Tx) error {
		var mirror string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM user_tenant_access
			WHERE user_id = $1::uuid AND target_tenant_id = $2::uuid AND target_user_id = $3::uuid AND revoked_at IS NULL`,
			targetUser, from.ID, userID).Scan(&mirror)
		if errors.Is(err, pgx.ErrNoRows) {
			failure = ErrNotLinked
			return nil
		}
		if err != nil {
			return err
		}
		var ustatus string
		var mfaOn bool
		err = tx.QueryRow(ctx, `SELECT status, mfa_enabled FROM users WHERE id = $1::uuid AND deleted_at IS NULL`, targetUser).Scan(&ustatus, &mfaOn)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && ustatus != "active") {
			failure = ErrInstituteUnavailable
			return nil
		}
		if err != nil {
			return err
		}
		needsStep := mfaOn
		if !needsStep && s.requireMFAForAdmins {
			if needsStep, err = isAdmin(ctx, tx, targetUser); err != nil {
				return err
			}
		}
		if needsStep {
			failure = ErrSignInRequired
			return nil
		}
		now := s.now()
		if out, err = s.openSession(ctx, tx, targetID, targetUser, uuid.NewString(), c, now); err != nil {
			return err
		}
		to := actor
		to.UserID = targetUser
		return audit.Record(ctx, tx, to, audit.Entry{Action: "iam.tenant_access.switch_in", ResourceType: "user_tenant_access", ResourceID: mirror,
			After: map[string]any{"fromInstitute": from.Code}})
	})
	if err != nil {
		return Institute{}, Tokens{}, err
	}
	if failure != nil {
		return Institute{}, Tokens{}, failure
	}

	// 3. The audit row in the institute the user left.
	err = tenancy.WithTenantTx(ctx, s.db, func(ctx context.Context, tx pgx.Tx) error {
		return audit.Record(ctx, tx, actor, audit.Entry{Action: "iam.tenant_access.switch_out", ResourceType: "user_tenant_access", ResourceID: userID,
			After: map[string]any{"toInstitute": target.Code}})
	})
	if err != nil {
		return Institute{}, Tokens{}, err
	}
	return target, out, nil
}
