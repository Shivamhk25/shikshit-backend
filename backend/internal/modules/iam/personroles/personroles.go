// Package personroles gives an account the role that goes with its person link (founder A-35): an account linked to
// a guardian gets the institute's Parent role, one linked to a student the Student role. A school then turns parent
// or student self-service off by changing that role.
//
// Rules enforced here (each has a test, through parentlinks and users):
//   - a grant made by a link is marked user_roles.reason = 'parent_link' or 'student_link' and granted_by = the
//     actor; an account that already holds the role (by hand or an earlier link) keeps that grant untouched;
//   - an institute without a live role of that code still saves the link (the outcome is "missing");
//   - removing a link takes back only the grant that link marked, never a role an admin assigned by hand;
//   - every grant or removal bumps the account's access version through the user_roles trigger (migration 000004),
//     which is what invalidates authz.Cache, so signed-in apps pick the change up.
//
// Callers record the outcome in the audit entry of the change that moved the link (parent_links.link/unlink
// after.parentRole, users.create/update after.personRole).
package personroles

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
)

// Reasons mark the user_roles rows a person link made, so removing the link can tell them apart from roles an admin
// assigned (whose reason is something else, or NULL).
const (
	ParentReason  = "parent_link"
	StudentReason = "student_link"
)

// What happened to the role, as recorded in the audit entry.
const (
	Granted = "granted" // the link made the grant
	Held    = "held"    // the account already had a grant of the role: untouched
	Missing = "missing" // the institute has no live role with that code: saved without a role
	Removed = "removed" // the grant the link had made was taken back
	Kept    = "kept"    // no link-made grant to take back: any hand-assigned role stays
)

type rule struct{ role, reason string }

// rules maps users.person_type to the role it gives. Staff links arrive with staff records (HRP) and give none.
var rules = map[string]rule{
	"guardian": {role: "parent", reason: ParentReason},
	"student":  {role: "student", reason: StudentReason},
}

// Grant gives the account the role that goes with personType, marked as made by the link. It returns "" for a type
// that has no role.
func Grant(ctx context.Context, tx pgx.Tx, a audit.Actor, userID, personType string) (string, error) {
	r, ok := rules[personType]
	if !ok {
		return "", nil
	}
	var tenantID, roleID string
	err := tx.QueryRow(ctx, `SELECT tenant_id::text, id::text FROM roles WHERE code = $1 AND deleted_at IS NULL`, r.role).Scan(&tenantID, &roleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Missing, nil
	}
	if err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO user_roles (tenant_id, user_id, role_id, granted_by, reason)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5) ON CONFLICT (user_id, role_id) DO NOTHING`,
		tenantID, userID, roleID, nullableUUID(a.UserID), r.reason)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return Held, nil
	}
	return Granted, nil
}

// Revoke removes the grants a link of personType made, and nothing else. It returns "" for a type that has no role.
func Revoke(ctx context.Context, tx pgx.Tx, userID, personType string) (string, error) {
	r, ok := rules[personType]
	if !ok {
		return "", nil
	}
	tag, err := tx.Exec(ctx, `DELETE FROM user_roles WHERE user_id = $1::uuid AND reason = $2`, userID, r.reason)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return Kept, nil
	}
	return Removed, nil
}

// Change is what Sync did, for the caller's audit entry. Empty fields mean nothing applied.
type Change struct {
	Role    string `json:"role,omitempty"`    // the role code the new link gives
	Granted string `json:"granted,omitempty"` // outcome of granting it
	Removed string `json:"removed,omitempty"` // outcome of taking back the old link's grant
}

// Empty reports whether Sync had nothing to do.
func (c Change) Empty() bool { return c == Change{} }

// Sync follows a change of the account's person link from beforeType to afterType (nil: no link). A change of type,
// or clearing the link, takes back the old type's link-made grant; the new type's role is then granted (an existing
// grant is left alone). A new person of the same type keeps the same role, so its grant stays.
func Sync(ctx context.Context, tx pgx.Tx, a audit.Actor, userID string, beforeType, afterType *string) (Change, error) {
	var c Change
	var err error
	if beforeType != nil && (afterType == nil || *afterType != *beforeType) {
		if c.Removed, err = Revoke(ctx, tx, userID, *beforeType); err != nil {
			return c, err
		}
	}
	if afterType != nil {
		c.Role = rules[*afterType].role
		if c.Granted, err = Grant(ctx, tx, a, userID, *afterType); err != nil {
			return c, err
		}
	}
	return c, nil
}

func nullableUUID(s string) any {
	if _, err := uuid.Parse(s); err != nil {
		return nil
	}
	return s
}
