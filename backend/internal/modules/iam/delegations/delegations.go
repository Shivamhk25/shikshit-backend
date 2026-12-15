// Package delegations implements IAM-06 Temporary access and delegation: lending one role's permissions to another
// user for a period. The rules, all enforced here or where access is resolved (internal/platform/authz):
//
//   - nobody lends what they do not hold, at that scope, through their own roles; lent permissions are not counted,
//     so a delegation cannot be passed on (authz.Effective.CanGrantPattern);
//   - nobody lends to themselves;
//   - a delegation has a start, an end and a reason; it ends by the clock when access is resolved, never by a job,
//     and can be revoked early; rows stay for the access review;
//   - if the grantor later loses a permission, the grantee loses it too (checked at resolution);
//   - every grant, revoke and use is in the audit trail.
package delegations

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/roles"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// MaxDuration is the longest a delegation may run. Provisional: the founder has not said (question Q-IAM06-1); it is
// the same 90 days as approval delegations.
const MaxDuration = 90 * 24 * time.Hour

// ErrNotFound is returned when the delegation does not exist, or has already ended and cannot be revoked.
var ErrNotFound = errors.New("delegations: not found")

// Delegation is one loan of a role, as the API shows it.
type Delegation struct {
	ID          string     `json:"id"`
	GranteeID   string     `json:"granteeId"`
	GranteeName string     `json:"granteeName"`
	RoleID      string     `json:"roleId"`
	RoleName    string     `json:"roleName"`
	GrantorID   string     `json:"grantorId"`
	GrantorName string     `json:"grantorName"`
	StartsAt    time.Time  `json:"startsAt"`
	EndsAt      time.Time  `json:"endsAt"`
	Reason      string     `json:"reason"`
	Status      string     `json:"status"` // scheduled | active | expired | revoked
	RevokedAt   *time.Time `json:"revokedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
}

// Input is what Create accepts.
type Input struct {
	GranteeID, RoleID string
	StartsAt          *time.Time // nil means now
	EndsAt            time.Time
	Reason            string
}

// Filter narrows a list. Status is "", "active" (running now), "scheduled", "expired" or "revoked".
type Filter struct{ GranteeID, Status string }

const columns = `d.id::text, d.grantee_id::text, ge.display_name, d.role_id::text, r.name, d.grantor_id::text, gr.display_name,
	d.starts_at, d.ends_at, d.reason,
	CASE WHEN d.revoked_at IS NOT NULL THEN 'revoked' WHEN d.ends_at <= now() THEN 'expired' WHEN d.starts_at > now() THEN 'scheduled' ELSE 'active' END,
	d.revoked_at, d.created_at`

const from = ` FROM access_delegations d
	JOIN users ge ON ge.tenant_id = d.tenant_id AND ge.id = d.grantee_id
	JOIN users gr ON gr.tenant_id = d.tenant_id AND gr.id = d.grantor_id
	JOIN roles r ON r.tenant_id = d.tenant_id AND r.id = d.role_id`

func scan(r interface{ Scan(...any) error }) (Delegation, error) {
	var x Delegation
	err := r.Scan(&x.ID, &x.GranteeID, &x.GranteeName, &x.RoleID, &x.RoleName, &x.GrantorID, &x.GrantorName,
		&x.StartsAt, &x.EndsAt, &x.Reason, &x.Status, &x.RevokedAt, &x.CreatedAt)
	return x, err
}

// Service reads and writes delegations.
type Service struct{ DB tenancy.Beginner }

// List returns delegations, newest first, at most 500.
func (s Service) List(ctx context.Context, f Filter) ([]Delegation, error) {
	out := []Delegation{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+from+`
			WHERE ($1 = '' OR d.grantee_id::text = $1)
			  AND ($2 = '' OR $2 = CASE WHEN d.revoked_at IS NOT NULL THEN 'revoked' WHEN d.ends_at <= now() THEN 'expired' WHEN d.starts_at > now() THEN 'scheduled' ELSE 'active' END)
			ORDER BY d.created_at DESC, d.id LIMIT 500`, f.GranteeID, f.Status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

func normalise(in Input, now time.Time) (Input, error) {
	var errs crud.FieldErrors
	in.Reason = strings.TrimSpace(in.Reason)
	errs.Required("reason", "A reason", in.Reason, 300)
	start := now
	if in.StartsAt != nil {
		start = *in.StartsAt
	}
	switch {
	case in.EndsAt.IsZero():
		errs.Add("endsAt", "required", "Choose when the access ends.")
	case !in.EndsAt.After(start) || !in.EndsAt.After(now):
		errs.Add("endsAt", "before_start", "The end must be in the future and after the start.")
	case in.EndsAt.Sub(start) > MaxDuration:
		errs.Add("endsAt", "too_long", "Temporary access can last at most 90 days.")
	}
	return in, errs.OrNil()
}

// Create lends a role to a user. caller is the grantor's own access without delegations (authz.Access.Base); the
// grantor is the actor. Every permission in the role must be one the grantor holds, at that scope.
func (s Service) Create(ctx context.Context, a audit.Actor, caller authz.Effective, in Input) (Delegation, error) {
	in, err := normalise(in, time.Now())
	if err != nil {
		return Delegation{}, err
	}
	if in.GranteeID == a.UserID {
		return Delegation{}, crud.FieldErrors{{Field: "granteeId", Code: "self_grant", Message: "You cannot give temporary access to yourself."}}
	}
	var out Delegation
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		t, _ := tenancy.FromContext(ctx)
		var fe crud.FieldErrors
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE id = $1::uuid AND status = 'active' AND deleted_at IS NULL`, in.GranteeID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			fe.Add("granteeId", "not_found", "This user does not exist or is not active.")
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM roles WHERE id = $1::uuid AND deleted_at IS NULL`, in.RoleID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			fe.Add("roleId", "not_found", "This role does not exist.")
		}
		if len(fe) > 0 {
			return fe
		}
		var catalog []string
		var bad []string
		rows, err := tx.Query(ctx, `SELECT code FROM permissions`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return err
			}
			catalog = append(catalog, c)
		}
		rows.Close()
		if rows, err = tx.Query(ctx, `SELECT permission_code, scope FROM role_permissions WHERE role_id = $1::uuid`, in.RoleID); err != nil {
			return err
		}
		for rows.Next() {
			var p, sc string
			if err := rows.Scan(&p, &sc); err != nil {
				return err
			}
			if !caller.CanGrantPattern(catalog, p, sc) {
				bad = append(bad, p)
			}
		}
		rows.Close()
		if rows.Err() != nil {
			return rows.Err()
		}
		if len(bad) > 0 {
			return roles.CannotGrantError{Permissions: bad}
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO access_delegations (tenant_id, grantee_id, role_id, grantor_id, starts_at, ends_at, reason)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, COALESCE($5, now()), $6, $7) RETURNING id::text`,
			t.ID, in.GranteeID, in.RoleID, a.UserID, in.StartsAt, in.EndsAt, in.Reason).Scan(&id); err != nil {
			return err
		}
		if out, err = scan(tx.QueryRow(ctx, `SELECT `+columns+from+` WHERE d.id = $1::uuid`, id)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "iam.delegation.grant", ResourceType: "access_delegation", ResourceID: id, After: out})
	})
	return out, err
}

// Revoke ends a delegation now. One that has already ended or been revoked is not found.
func (s Service) Revoke(ctx context.Context, a audit.Actor, id string) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := scan(tx.QueryRow(ctx, `SELECT `+columns+from+` WHERE d.id = $1::uuid AND d.revoked_at IS NULL AND d.ends_at > now()`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE access_delegations SET revoked_at = now(), revoked_by = $2::uuid WHERE id = $1::uuid`, id, a.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "iam.delegation.revoke", ResourceType: "access_delegation", ResourceID: id, Before: before})
	})
}
