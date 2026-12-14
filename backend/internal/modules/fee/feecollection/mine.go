package feecollection

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// AccountReceipt returns a receipt for one of the signed-in parent's children, or for the signed-in student
// themself (stuscope.SelfOrChildOfAccount, SLF-07), and records the view as fee.receipt_view. A receipt of any
// other student, of a deleted student, or a malformed id is ErrNotFound, so receipt ids cannot be probed.
func (s Service) AccountReceipt(ctx context.Context, a audit.Actor, userID, receiptID string) (Receipt, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return Receipt{}, ErrNotFound
	}
	rid, err := uuid.Parse(receiptID)
	if err != nil {
		return Receipt{}, ErrNotFound
	}
	var r Receipt
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fee_receipts r
			JOIN students st ON st.tenant_id = r.tenant_id AND st.id = r.student_id AND st.deleted_at IS NULL
			WHERE r.id = $2::uuid AND `+stuscope.SelfOrChildOfAccount("r.student_id", "$1")+`)`, uid.String(), rid.String()).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		var err error
		if r, err = loadReceipt(ctx, tx, rid.String()); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "fee.receipt_view", ResourceType: "fee_receipt", ResourceID: r.ID,
			After: map[string]string{"studentId": r.StudentID, "number": r.Number}})
	})
	return r, err
}
