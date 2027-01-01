package broadcast

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/jobs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/messaging"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// sendJob is the payload of a scheduled delivery. It holds the notice id only, never its text.
type sendJob struct {
	ID string `json:"id"`
}

// Publish sends a draft now, or schedules it when its send time is still ahead. It answers 409 not_draft for any other
// status and 409 channel_unavailable when the notice uses email and the school has none.
func (s Service) Publish(ctx context.Context, a audit.Actor, id string) (Item, error) {
	var out Item
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		status, err := s.visible(ctx, tx, id, a.UserID)
		if err != nil {
			return err
		}
		if status != StatusDraft {
			return ErrNotDraft
		}
		n, err := s.find(ctx, tx, id)
		if err != nil {
			return err
		}
		if s.Mail == nil && hasChannel(n.Channels, ChannelEmail) {
			return ErrNoEmail
		}
		if n.SendAt != nil && n.SendAt.After(s.now()) {
			if _, err := tx.Exec(ctx, `UPDATE `+s.Kind.Table+` SET status = 'scheduled', updated_by = NULLIF($2, '')::uuid WHERE id::text = $1`, id, a.UserID); err != nil {
				return err
			}
			if err := jobs.Enqueue(ctx, tx, s.Kind.Job, sendJob{ID: id}, *n.SendAt); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, a, audit.Entry{Action: s.Kind.Action + ".schedule", ResourceType: s.Kind.ResourceType, ResourceID: id,
				After: map[string]any{"sendAt": n.SendAt}}); err != nil {
				return err
			}
		} else if err := s.deliver(ctx, tx, a, n); err != nil {
			return err
		}
		out, err = s.find(ctx, tx, id)
		return err
	})
	return out, err
}

// find reads one notice inside tx, with no caller limit (the caller has already been checked).
func (s Service) find(ctx context.Context, tx pgx.Tx, id string) (Item, error) {
	return s.store("").GetIn(ctx, tx, id)
}

func hasChannel(list []string, c string) bool {
	for _, x := range list {
		if x == c {
			return true
		}
	}
	return false
}

type person struct{ id, email, name, personType string }

// recipients are the active accounts the notice is for. Everyone: all active accounts. Roles: holders of the chosen
// roles right now. Class sections: the students enrolled in them and the guardian accounts linked to those students
// (a link the school marked "no access" is left out).
func (s Service) recipients(ctx context.Context, tx pgx.Tx, n Item) ([]person, error) {
	const cols = `u.id::text, COALESCE(u.email::text, ''), u.display_name, COALESCE(u.person_type, '')`
	const live = `u.status = 'active' AND u.deleted_at IS NULL`
	var sql string
	args := []any{n.AudienceIds}
	switch n.AudienceKind {
	case AudienceEveryone:
		sql, args = `SELECT `+cols+` FROM users u WHERE `+live, nil
	case AudienceRoles:
		sql = `SELECT DISTINCT ` + cols + ` FROM users u
			JOIN user_roles ur ON ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now())
			JOIN roles r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL AND r.id::text = ANY($1)
			WHERE ` + live
	default:
		sql = `WITH enrolled AS (
				SELECT DISTINCT e.student_id FROM class_section_mappings m
				JOIN student_enrollments e ON e.tenant_id = m.tenant_id AND e.year_id = m.year_id AND e.class_id = m.class_id
					AND e.section_id = m.section_id AND e.status = 'enrolled' AND e.deleted_at IS NULL
				WHERE m.id::text = ANY($1) AND m.deleted_at IS NULL)
			SELECT DISTINCT ` + cols + ` FROM users u WHERE ` + live + ` AND (
				(u.person_type = 'student' AND u.person_id IN (SELECT student_id FROM enrolled))
				OR (u.person_type = 'guardian' AND u.person_id IN (SELECT sg.guardian_id FROM student_guardians sg
					WHERE sg.student_id IN (SELECT student_id FROM enrolled) AND NOT sg.no_access AND sg.deleted_at IS NULL)))`
	}
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []person
	for rows.Next() {
		var p person
		if err := rows.Scan(&p.id, &p.email, &p.name, &p.personType); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func excerpt(n Item) string {
	text := n.Body
	if n.Summary != nil {
		text = *n.Summary
	}
	if utf8.RuneCountInString(text) > 200 {
		text = string([]rune(text)[:199]) + "…"
	}
	return text
}

// deliver records who is reached, notifies them in the app and queues the emails, marks the notice sent and audits it.
// It runs inside tx, so either everything happens or nothing does. A notification that cannot be stored fails the whole
// delivery (the job retries); an email address that cannot be used is skipped.
func (s Service) deliver(ctx context.Context, tx pgx.Tx, a audit.Actor, n Item) error {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return tenancy.ErrNoTenant
	}
	who, err := s.recipients(ctx, tx, n)
	if err != nil {
		return err
	}
	ids := make([]string, len(who))
	for i, p := range who {
		ids[i] = p.id
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO `+s.Kind.RecipientTable+` (tenant_id, owner_id, user_id) SELECT $1, $2::uuid, unnest($3::uuid[])`, t.ID, n.ID, ids); err != nil {
			return err
		}
	}
	if hasChannel(n.Channels, ChannelInApp) {
		// Parents and students cannot read a notice through the staff route (their grants are own_children and self), so
		// they are sent to the recipient-scoped one; everyone else to the staff route.
		var family, staff []string
		for _, p := range who {
			if p.personType == "guardian" || p.personType == "student" {
				family = append(family, p.id)
			} else {
				staff = append(staff, p.id)
			}
		}
		for _, g := range []struct {
			ids  []string
			link string
		}{{staff, s.Kind.Path + "/" + n.ID}, {family, "/me" + s.Kind.Path + "/" + n.ID}} {
			if len(g.ids) == 0 {
				continue
			}
			if err := notify.Notify(ctx, tx, g.ids, notify.Notification{Kind: s.Kind.NotifyKind, Title: s.title(n), Body: excerpt(n), Link: g.link}); err != nil {
				return err
			}
		}
	}
	if hasChannel(n.Channels, ChannelEmail) {
		for _, p := range who {
			if p.email == "" {
				continue
			}
			_, err := s.Mail.Queue(ctx, tx, messaging.Email{To: p.email, ToName: strings.ReplaceAll(p.name, "\n", " "), Subject: oneLine(s.title(n)), Text: n.Body})
			if err != nil && !errors.Is(err, messaging.ErrInvalidEmail) {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE `+s.Kind.Table+` SET status = 'sent', sent_at = $2, reached_count = $3 WHERE id::text = $1`, n.ID, s.now(), len(ids)); err != nil {
		return err
	}
	return audit.Record(ctx, tx, a, audit.Entry{Action: s.Kind.Action + ".send", ResourceType: s.Kind.ResourceType, ResourceID: n.ID,
		After: map[string]any{"reached": len(ids), "channels": n.Channels}})
}

// title is what the notification and the email show: the notice's title, or the kind's fallback when it has none.
func (s Service) title(n Item) string {
	if n.Title == "" {
		return s.Kind.FallbackTitle
	}
	return n.Title
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Handlers returns the job handler that delivers scheduled notices. The job is a no-op when the notice was deleted or
// is no longer scheduled, so a retry or a duplicate never sends twice.
func (s Service) Handlers() map[string]jobs.Handler {
	return map[string]jobs.Handler{s.Kind.Job: func(ctx context.Context, j jobs.Job) error {
		var p sendJob
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return jobs.Permanent(err)
		}
		return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
			var status string
			err := tx.QueryRow(ctx, `SELECT status FROM `+s.Kind.Table+` WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, p.ID).Scan(&status)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != StatusScheduled) {
				return nil
			}
			if err != nil {
				return err
			}
			n, err := s.find(ctx, tx, p.ID)
			if err != nil {
				return err
			}
			if s.Mail == nil && hasChannel(n.Channels, ChannelEmail) {
				return jobs.Permanent(ErrNoEmail)
			}
			return s.deliver(ctx, tx, audit.Actor{System: true, Source: "job"}, n)
		})
	}}
}
