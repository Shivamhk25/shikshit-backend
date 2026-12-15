package identity

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// recordSignIn writes one sign_in_events row (IAM-04) in the sign-in transaction. userID is empty when the username
// matched no account; failureReason is empty for a success.
func recordSignIn(ctx context.Context, tx pgx.Tx, tenantID, userID, method, failureReason string, c Client, now time.Time) error {
	outcome := "success"
	if failureReason != "" {
		outcome = "failure"
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO sign_in_events (tenant_id, user_id, occurred_at, outcome, method, failure_reason, client, ip, user_agent)
		VALUES ($1, NULLIF($2, '')::uuid, $3, $4, $5, NULLIF($6, ''), $7, $8, left(NULLIF($9, ''), 500))`,
		tenantID, userID, now, outcome, method, failureReason, clientName(c.Name), parseIP(c.IP), c.UserAgent)
	return err
}
