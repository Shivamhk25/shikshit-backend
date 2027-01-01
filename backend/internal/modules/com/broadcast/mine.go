package broadcast

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Mine is a sent notice as the person it was delivered to sees it. It leaves out the audience, the channels and the
// count of people reached, which are the school's business.
type Mine struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	Summary    *string    `json:"summary"`
	Importance string     `json:"importance"`
	SentAt     time.Time  `json:"sentAt"`
	ReadAt     *time.Time `json:"readAt"`
}

// GetMine returns one notice that was delivered to the caller and marks it read. The check is the delivery record
// itself (<kind>_recipients, written when the notice was sent), not a class section or a permission on the notice, so
// a parent or student reads exactly what was sent to them. A draft, a scheduled or a deleted notice, one sent to
// someone else and one of another institute all answer ErrNotFound. The audit row keeps no text.
func (s Service) GetMine(ctx context.Context, a audit.Actor, id string) (Mine, error) {
	var out Mine
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT n.id::text, n.title, n.body, n.summary, n.importance, n.sent_at, r.read_at
			FROM `+s.Kind.Table+` n JOIN `+s.Kind.RecipientTable+` r ON r.tenant_id = n.tenant_id AND r.owner_id = n.id
			WHERE n.id::text = $1 AND r.user_id::text = $2 AND n.status = 'sent' AND n.deleted_at IS NULL
			FOR UPDATE OF r`, id, a.UserID).Scan(&out.ID, &out.Title, &out.Body, &out.Summary, &out.Importance, &out.SentAt, &out.ReadAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if out.Title == "" {
			out.Title = s.Kind.FallbackTitle
		}
		first := out.ReadAt == nil
		if first {
			now := s.now()
			out.ReadAt = &now
			if _, err := tx.Exec(ctx, `UPDATE `+s.Kind.RecipientTable+` SET read_at = $3 WHERE owner_id::text = $1 AND user_id::text = $2`, id, a.UserID, now); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: s.Kind.Action + ".read", ResourceType: s.Kind.ResourceType, ResourceID: id,
			After: map[string]any{"firstRead": first}})
	})
	return out, err
}
