package audit

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Read is one read of sensitive data, recorded in data_access_log. Fields names the kinds of data returned (for
// example "guardian_phone"), never their values. ResourceID is empty for a list.
type Read struct {
	ResourceType string
	ResourceID   string
	Fields       []string
	Purpose      string
}

// RecordRead inserts a data_access_log row inside tx, which must be bound to the institute. Call it in the same
// transaction as the read so the read and its record commit or roll back together. The actor must be a user.
func RecordRead(ctx context.Context, tx pgx.Tx, actor Actor, r Read) error {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return tenancy.ErrNoTenant
	}
	fields := r.Fields
	if fields == nil {
		fields = []string{}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO data_access_log (tenant_id, user_id, resource_type, resource_id, fields, purpose, request_id)
		VALUES ($1, $2::uuid, $3, NULLIF($4, ''), $5, NULLIF($6, ''), NULLIF($7, ''))`,
		t.ID, actor.UserID, r.ResourceType, r.ResourceID, fields, r.Purpose, actor.RequestID)
	return err
}
