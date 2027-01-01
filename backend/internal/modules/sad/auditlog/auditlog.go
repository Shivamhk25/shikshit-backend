// Package auditlog implements SAD-07: read-only investigation of the audit trail and the sensitive-read log across
// institutes, for platform (Super Admin) users.
//
// Rules enforced here (each has a test):
//   - a date range is required and at most 31 days wide;
//   - results are keyset-paged (newest first, by time then id), at most 100 rows a page;
//   - the before/after snapshots, IP address, user agent and meta of audit rows are never returned, so the console
//     shows who did what and when, not the personal data inside a change;
//   - reading the sensitive-read log is itself written to the audit trail (platform actor, filters used).
package auditlog

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Limits.
const (
	MaxRange     = 31 * 24 * time.Hour
	DefaultLimit = 50
	MaxLimit     = 100
)

// Query is the shared filter set. From and To are required.
type Query struct {
	From, To     time.Time
	InstituteID  string
	ActorType    string // events only
	ActorID      string // events: actor_id; data access: user_id
	Action       string // events only
	ResourceType string
	Limit        int
	Cursor       string
}

// Event is one audit row without its snapshots.
type Event struct {
	ID           int64     `json:"id"`
	InstituteID  *string   `json:"instituteId"`
	OccurredAt   time.Time `json:"occurredAt"`
	ActorType    string    `json:"actorType"`
	ActorID      *string   `json:"actorId"`
	Source       string    `json:"source"`
	Action       string    `json:"action"`
	ResourceType string    `json:"resourceType"`
	ResourceID   *string   `json:"resourceId"`
	RequestID    *string   `json:"requestId"`
}

// Access is one sensitive-read row.
type Access struct {
	ID           int64     `json:"id"`
	InstituteID  string    `json:"instituteId"`
	OccurredAt   time.Time `json:"occurredAt"`
	UserID       string    `json:"userId"`
	ResourceType string    `json:"resourceType"`
	ResourceID   *string   `json:"resourceId"`
	Fields       []string  `json:"fields"`
	Purpose      *string   `json:"purpose"`
	RequestID    *string   `json:"requestId"`
}

// Page carries the cursor for the next page ("" on the last one).
type Page[T any] struct {
	Items      []T
	NextCursor string
}

// Service reads the logs.
type Service struct{ DB tenancy.Beginner }

func (s Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return tenancy.WithTx(ctx, s.DB, "", tenancy.TierPlatform, fn)
}

type cursor struct {
	at time.Time
	id int64
}

func encode(at time.Time, id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + strconv.FormatInt(id, 10)))
}

func decode(s string) (*cursor, bool) {
	if s == "" {
		return nil, true
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, false
	}
	a, b, ok := strings.Cut(string(raw), "|")
	if !ok {
		return nil, false
	}
	at, err1 := time.Parse(time.RFC3339Nano, a)
	id, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil {
		return nil, false
	}
	return &cursor{at, id}, true
}

func (q *Query) validate() (*cursor, error) {
	var fe crud.FieldErrors
	switch {
	case q.From.IsZero() || q.To.IsZero():
		fe.Add("from", "required", "Choose a start and an end date.")
	case !q.To.After(q.From):
		fe.Add("to", "range_invalid", "The end must be after the start.")
	case q.To.Sub(q.From) > MaxRange:
		fe.Add("to", "range_too_wide", "Choose at most 31 days at a time.")
	}
	for f, v := range map[string]string{"instituteId": q.InstituteID, "actorId": q.ActorID} {
		if v != "" {
			if _, err := uuid.Parse(v); err != nil {
				fe.Add(f, "invalid", "Not a valid id.")
			}
		}
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	if q.Limit > MaxLimit {
		fe.Add("limit", "too_large", "At most 100 rows a page.")
	}
	c, ok := decode(q.Cursor)
	if !ok {
		fe.Add("cursor", "invalid", "The page cursor is not valid.")
	}
	if len(fe) > 0 {
		return nil, fe
	}
	return c, nil
}

// args builds the common WHERE and its arguments; col names differ per table.
type where struct {
	sql  []string
	args []any
}

func (w *where) add(cond string, v any) {
	w.args = append(w.args, v)
	w.sql = append(w.sql, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(w.args))))
}

func (q Query) base(c *cursor) *where {
	w := &where{}
	w.add("occurred_at >= ?", q.From)
	w.add("occurred_at < ?", q.To)
	if q.InstituteID != "" {
		w.add("tenant_id = ?::uuid", q.InstituteID)
	}
	if q.ResourceType != "" {
		w.add("resource_type = ?", q.ResourceType)
	}
	if c != nil {
		w.args = append(w.args, c.at, c.id)
		n := strconv.Itoa(len(w.args))
		w.sql = append(w.sql, "(occurred_at, id) < ($"+strconv.Itoa(len(w.args)-1)+", $"+n+")")
	}
	return w
}

// Events lists audit rows, newest first.
func (s Service) Events(ctx context.Context, q Query) (Page[Event], error) {
	c, err := q.validate()
	if err != nil {
		return Page[Event]{}, err
	}
	w := q.base(c)
	if q.ActorType != "" {
		w.add("actor_type = ?", q.ActorType)
	}
	if q.ActorID != "" {
		w.add("actor_id = ?::uuid", q.ActorID)
	}
	if q.Action != "" {
		w.add("action = ?", q.Action)
	}
	out := Page[Event]{Items: []Event{}}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, tenant_id::text, occurred_at, actor_type, actor_id::text, source, action, resource_type, resource_id, request_id
			FROM audit_log WHERE `+strings.Join(w.sql, " AND ")+` ORDER BY occurred_at DESC, id DESC LIMIT `+strconv.Itoa(q.Limit+1), w.args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			if err := rows.Scan(&e.ID, &e.InstituteID, &e.OccurredAt, &e.ActorType, &e.ActorID, &e.Source, &e.Action, &e.ResourceType, &e.ResourceID, &e.RequestID); err != nil {
				return err
			}
			out.Items = append(out.Items, e)
		}
		return rows.Err()
	})
	if err != nil {
		return Page[Event]{}, err
	}
	if len(out.Items) > q.Limit {
		out.Items = out.Items[:q.Limit]
		last := out.Items[q.Limit-1]
		out.NextCursor = encode(last.OccurredAt, last.ID)
	}
	return out, nil
}

// DataAccess lists sensitive reads, newest first. The read is itself audited in the same transaction.
func (s Service) DataAccess(ctx context.Context, a audit.Actor, q Query) (Page[Access], error) {
	c, err := q.validate()
	if err != nil {
		return Page[Access]{}, err
	}
	w := q.base(c)
	if q.ActorID != "" {
		w.add("user_id = ?::uuid", q.ActorID)
	}
	out := Page[Access]{Items: []Access{}}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, tenant_id::text, occurred_at, user_id::text, resource_type, resource_id, fields, purpose, request_id
			FROM data_access_log WHERE `+strings.Join(w.sql, " AND ")+` ORDER BY occurred_at DESC, id DESC LIMIT `+strconv.Itoa(q.Limit+1), w.args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Access
			if err := rows.Scan(&e.ID, &e.InstituteID, &e.OccurredAt, &e.UserID, &e.ResourceType, &e.ResourceID, &e.Fields, &e.Purpose, &e.RequestID); err != nil {
				return err
			}
			out.Items = append(out.Items, e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.RecordPlatform(ctx, tx, a, q.InstituteID, audit.Entry{Action: "sad.audit.data_access.read", ResourceType: "data_access_log",
			After: map[string]any{"from": q.From, "to": q.To, "instituteId": q.InstituteID, "userId": q.ActorID, "resourceType": q.ResourceType, "returned": min(len(out.Items), q.Limit)}})
	})
	if err != nil {
		return Page[Access]{}, err
	}
	if len(out.Items) > q.Limit {
		out.Items = out.Items[:q.Limit]
		last := out.Items[q.Limit-1]
		out.NextCursor = encode(last.OccurredAt, last.ID)
	}
	return out, nil
}
