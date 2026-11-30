package feecollection

import (
	"context"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
)

// RefundTypeKey is the approval workflow of refunds and cancellations.
const RefundTypeKey = "fee.payment_refund"

// RefundApprovePermission is what the approver needs: an Accountant (fee.*.*) or the Admin; the Principal only views.
const RefundApprovePermission = "fee.payment_refunds.edit"

// RegisterRefunds adds the refund workflow to the registry the approval service uses. The request is scoped to the
// refund itself, so only a school-wide grant may decide it. Approving makes it count; rejecting or withdrawing frees
// the money it held back.
func RegisterRefunds(reg *approvals.Registry) error {
	return reg.Register(approvals.Type{
		Key: RefundTypeKey, Title: "Fee refund",
		Steps: []approvals.Step{{Name: "Approval", Permission: RefundApprovePermission}},
		Scope: func(_ context.Context, _ pgx.Tx, subjectID string) (string, string, error) {
			return "fee_refund", subjectID, nil
		},
		OnApproved:  decideRefund("approved", "fee_refunds.approve"),
		OnRejected:  decideRefund("rejected", "fee_refunds.reject"),
		OnCancelled: decideRefund("cancelled", "fee_refunds.withdraw"),
	})
}

// decideRefund moves a requested refund to status inside the deciding transaction. A refund no longer requested is
// left alone, so a hook that runs twice writes nothing.
func decideRefund(status, action string) approvals.Hook {
	return func(ctx context.Context, tx pgx.Tx, actor audit.Actor, r approvals.Request) error {
		tag, err := tx.Exec(ctx, `UPDATE fee_refunds SET status = $2, decided_at = now(), decided_by = $3::uuid WHERE id::text = $1 AND status = 'requested'`,
			r.SubjectID, status, actor.UserID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: action, ResourceType: "fee_refund", ResourceID: r.SubjectID,
			Before: map[string]any{"status": "requested"}, After: map[string]any{"status": status, "approvalRequestId": r.ID}})
	}
}

func trunc300(v string) string {
	if utf8.RuneCountInString(v) <= 300 {
		return v
	}
	return string([]rune(v)[:299]) + "…"
}
