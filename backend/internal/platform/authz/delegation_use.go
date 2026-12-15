package authz

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// UsesDelegation reports whether the access check for this permission passes only because of a delegation (IAM-06).
func (a Access) UsesDelegation(permission string) bool {
	return a.Delegated && a.Effective.Can(permission) && !a.Base.Can(permission)
}

// RecordDelegationUse writes the audit row for a request that was allowed only by a delegation.
func (s Service) RecordDelegationUse(ctx context.Context, actor audit.Actor, operationID, permission string) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		return audit.Record(ctx, tx, actor, audit.Entry{Action: "iam.delegation.use", ResourceType: "operation", ResourceID: operationID,
			After: map[string]string{"permission": permission}})
	})
}

// RecordDelegationUse forwards to the service (the cache only remembers access).
func (c *Cache) RecordDelegationUse(ctx context.Context, actor audit.Actor, operationID, permission string) error {
	return c.Next.RecordDelegationUse(ctx, actor, operationID, permission)
}
