// Package accessreview implements IAM-04: the login history and the access review report.
//
// Login history reads sign_in_events. IP address and user agent are personal data: they come back only when the caller
// passes network=true (the API sets it from iam.login_network.view), and then the read is also written to
// data_access_log. Every read is audited without the search text. The review report lists users with roles, the
// number of permissions their roles grant, the sensitive ones, last sign-in and dormancy, and lets a reviewer record a
// keep or revoke decision. A decision is a record: it does not change the account.
package accessreview

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Limits and defaults (APPROVALS Q: retention and dormancy threshold are open).
const (
	DefaultDormantDays = 90
	MaxDormantDays     = 3650
	DefaultRangeDays   = 30
	MaxRangeDays       = 92
	MaxNoteLength      = 500
)

// ErrNotFound is returned when the user is not in this institute.
var ErrNotFound = resource.ErrNotFound

// Service reads and records access review data.
type Service struct{ DB tenancy.Beginner }

// Event is one sign-in attempt. IP and UserAgent are nil when the caller may not see network details.
type Event struct {
	ID            int64
	OccurredAt    time.Time
	UserID        *string
	Username      *string
	DisplayName   *string
	Outcome       string
	Method        string
	FailureReason *string
	Client        string
	IP, UserAgent *string
}

// EventFilter narrows the history. From and To are both set by the caller of List.
type EventFilter struct {
	UserID  string
	Outcome string
	From    time.Time
	To      time.Time
}

// ValidateRange fills the default 30-day window and rejects a window longer than 92 days.
func ValidateRange(from, to *time.Time, now time.Time) (time.Time, time.Time, error) {
	t := now
	if to != nil {
		t = *to
	}
	f := t.AddDate(0, 0, -DefaultRangeDays)
	if from != nil {
		f = *from
	}
	var errs crud.FieldErrors
	if !f.Before(t) {
		errs.Add("from", "invalid_range", "From must be before to.")
	} else if t.Sub(f) > MaxRangeDays*24*time.Hour {
		errs.Add("from", "range_too_long", "The date range may be at most 92 days.")
	}
	if len(errs) > 0 {
		return f, t, errs
	}
	return f, t, nil
}

// ListEvents returns one page of sign-in attempts, newest first, and audits the read.
func (s Service) ListEvents(ctx context.Context, a audit.Actor, q crud.ListQuery, f EventFilter, network bool) (crud.Page[Event], error) {
	out := crud.Page[Event]{Page: q.Page, Size: q.Size, Items: []Event{}}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT e.id, e.occurred_at, e.user_id::text, u.username::text, u.display_name, e.outcome, e.method, e.failure_reason,
			       e.client, host(e.ip), e.user_agent, count(*) OVER()
			FROM sign_in_events e
			LEFT JOIN users u ON u.tenant_id = e.tenant_id AND u.id = e.user_id
			WHERE e.occurred_at >= $1 AND e.occurred_at < $2
			  AND ($3 = '' OR e.user_id = NULLIF($3, '')::uuid)
			  AND ($4 = '' OR e.outcome = $4)
			ORDER BY e.occurred_at DESC, e.id DESC
			LIMIT $5 OFFSET $6`, f.From, f.To, f.UserID, f.Outcome, q.Size, q.Offset())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			if err := rows.Scan(&e.ID, &e.OccurredAt, &e.UserID, &e.Username, &e.DisplayName, &e.Outcome, &e.Method,
				&e.FailureReason, &e.Client, &e.IP, &e.UserAgent, &out.Total); err != nil {
				return err
			}
			if !network {
				e.IP, e.UserAgent = nil, nil
			}
			out.Items = append(out.Items, e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		meta := map[string]any{"page": q.Page, "size": q.Size, "userId": f.UserID, "outcome": f.Outcome, "network": network}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "login_history.list", ResourceType: "sign_in_event", After: meta}); err != nil {
			return err
		}
		if !network || a.UserID == "" {
			return nil
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO data_access_log (tenant_id, user_id, resource_type, fields, purpose, request_id)
			VALUES (app_current_tenant(), $1::uuid, 'sign_in_event', ARRAY['ip', 'user_agent'], 'access review', NULLIF($2, ''))`,
			a.UserID, a.RequestID)
		return err
	})
	return out, err
}

// Review is one user in the access review report.
type Review struct {
	UserID, Username, DisplayName, Status string
	Roles                                 []string
	PermissionCount                       int
	SensitivePermissions                  []string
	LastSignInAt                          *time.Time
	Dormant                               bool
	LastDecision                          *string
	LastDecisionAt                        *time.Time
}

// ReviewFilter narrows the report. DormantDays is how long without a sign-in makes an account dormant.
type ReviewFilter struct {
	DormantDays   int
	OnlyDormant   bool
	OnlySensitive bool
}

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"displayName": "lower(u.display_name)", "username": "lower(u.username)", "lastSignInAt": "u.last_login_at"}

// DefaultSort lists users by name.
const DefaultSort = "displayName"

// List returns one page of the access review report in a single query (roles, grants and the latest decision are
// aggregated per user, not fetched per row) and audits the read.
func (s Service) List(ctx context.Context, a audit.Actor, q crud.ListQuery, f ReviewFilter) (crud.Page[Review], error) {
	out := crud.Page[Review]{Page: q.Page, Size: q.Size, Items: []Review{}}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH r AS (
			  SELECT u.id, u.username::text AS username, u.display_name, u.status, u.last_login_at,
			         COALESCE(ro.roles, '{}') AS roles, COALESCE(g.total, 0) AS total, COALESCE(g.sens, '{}') AS sens,
			         d.decision, d.decided_at,
			         (u.status <> 'disabled' AND COALESCE(u.last_login_at, u.created_at) < now() - make_interval(days => $1)) AS dormant, u.created_at
			  FROM users u
			  LEFT JOIN LATERAL (
			    SELECT array_agg(DISTINCT x.name ORDER BY x.name) AS roles FROM user_roles ur
			    JOIN roles x ON x.tenant_id = ur.tenant_id AND x.id = ur.role_id AND x.deleted_at IS NULL
			    WHERE ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now())) ro ON true
			  LEFT JOIN LATERAL (
			    SELECT count(DISTINCT p.code)::int AS total, array_agg(DISTINCT p.code ORDER BY p.code) FILTER (WHERE p.sensitive) AS sens
			    FROM user_roles ur
			    JOIN roles x ON x.tenant_id = ur.tenant_id AND x.id = ur.role_id AND x.deleted_at IS NULL
			    JOIN role_permissions rp ON rp.tenant_id = ur.tenant_id AND rp.role_id = ur.role_id
			    JOIN permissions p ON
			         (COALESCE(NULLIF(split_part(rp.permission_code, '.', 1), ''), '*') IN ('*', p.module))
			     AND (COALESCE(NULLIF(split_part(rp.permission_code, '.', 2), ''), '*') IN ('*', p.resource))
			     AND (COALESCE(NULLIF(split_part(rp.permission_code, '.', 3), ''), '*') IN ('*', p.action))
			    WHERE ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now())) g ON true
			  LEFT JOIN LATERAL (
			    SELECT decision, decided_at FROM access_review_decisions
			    WHERE tenant_id = u.tenant_id AND user_id = u.id ORDER BY decided_at DESC, id DESC LIMIT 1) d ON true
			  WHERE u.deleted_at IS NULL
			    AND ($2 = '' OR u.display_name ILIKE $2 OR u.username::text ILIKE $2))
			SELECT id::text, username, display_name, status, last_login_at, roles, total, sens, decision, decided_at, dormant,
			       count(*) OVER()
			FROM r u
			WHERE (NOT $3 OR dormant) AND (NOT $4 OR cardinality(sens) > 0)
			ORDER BY `+q.OrderBy+`, u.id
			LIMIT $5 OFFSET $6`, f.DormantDays, likeOrEmpty(q.Search), f.OnlyDormant, f.OnlySensitive, q.Size, q.Offset())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v Review
			if err := rows.Scan(&v.UserID, &v.Username, &v.DisplayName, &v.Status, &v.LastSignInAt, &v.Roles, &v.PermissionCount,
				&v.SensitivePermissions, &v.LastDecision, &v.LastDecisionAt, &v.Dormant, &out.Total); err != nil {
				return err
			}
			out.Items = append(out.Items, v)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "access_review.list", ResourceType: "user",
			After: map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "dormantDays": f.DormantDays,
				"onlyDormant": f.OnlyDormant, "onlySensitive": f.OnlySensitive}})
	})
	return out, err
}

func likeOrEmpty(search string) string {
	if search == "" {
		return ""
	}
	return crud.LikePattern(search)
}

// Decision is a recorded keep or revoke.
type Decision struct {
	ID, UserID, Decision string
	Note                 *string
	DecidedBy            string
	DecidedAt            time.Time
}

// Decide records a decision for a user and audits it. The audit row holds the decision, not the note.
func (s Service) Decide(ctx context.Context, a audit.Actor, userID, decision string, note *string) (Decision, error) {
	var errs crud.FieldErrors
	if decision != "keep" && decision != "revoke" {
		errs.Add("decision", "invalid_decision", "Decision must be keep or revoke.")
	}
	note = crud.TrimPtr(note)
	if note != nil && len(*note) > MaxNoteLength {
		errs.Add("note", "too_long", "The note may be at most 500 characters.")
	}
	if len(errs) > 0 {
		return Decision{}, errs
	}
	var d Decision
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO access_review_decisions (tenant_id, user_id, decision, note, decided_by)
			SELECT u.tenant_id, u.id, $2, $3, $4::uuid FROM users u WHERE u.id = $1::uuid AND u.deleted_at IS NULL
			RETURNING id::text, user_id::text, decision, note, decided_by::text, decided_at`, userID, decision, note, a.UserID).
			Scan(&d.ID, &d.UserID, &d.Decision, &d.Note, &d.DecidedBy, &d.DecidedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "access_review.decide", ResourceType: "user", ResourceID: userID,
			After: map[string]any{"decision": decision, "hasNote": note != nil}})
	})
	return d, err
}
