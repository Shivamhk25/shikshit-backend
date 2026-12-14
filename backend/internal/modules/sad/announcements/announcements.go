// Package announcements implements SAD-08: notices the Shikshit team broadcasts to institutes, and the platform's
// read-only maintenance mode (decision 0034).
//
// Rules enforced here (each has a test):
//   - everything runs in a platform-tier transaction; the tables have no tenant_id and only the platform tier may
//     touch them;
//   - a notice has a title, a body, a severity, an end after its start and no longer than 90 days; targets are known
//     institutes (none listed = every institute);
//   - an institute is shown only the notices that target it (or everyone) and are live right now;
//   - every change (notice created or withdrawn, maintenance switched) is in the audit trail as the platform user.
//
// Maintenance mode itself is enforced by the API layer (apiv1), which asks State before every institute write.
package announcements

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned for an unknown notice.
var ErrNotFound = errors.New("announcements: not found")

// MaxDuration is the longest a notice may run.
const MaxDuration = 90 * 24 * time.Hour

// Announcement is one notice.
type Announcement struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Body         string    `json:"body"`
	Severity     string    `json:"severity"`
	InstituteIDs []string  `json:"instituteIds"`
	StartsAt     time.Time `json:"startsAt"`
	EndsAt       time.Time `json:"endsAt"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Input creates a notice. Zero StartsAt means now.
type Input struct {
	Title, Body, Severity string
	InstituteIDs          []string
	StartsAt, EndsAt      time.Time
}

// Maintenance is the maintenance-mode state.
type Maintenance struct {
	Enabled   bool       `json:"enabled"`
	Message   string     `json:"message"`
	ETA       *time.Time `json:"eta"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// MaintenanceInput switches maintenance mode.
type MaintenanceInput struct {
	Enabled bool
	Message string
	ETA     *time.Time
}

// Service manages notices and maintenance mode.
type Service struct {
	DB  tenancy.Beginner
	Now func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return tenancy.WithTx(ctx, s.DB, "", tenancy.TierPlatform, fn)
}

const columns = `id::text, title, body, severity, institute_ids::text[], starts_at, ends_at, created_at`

func scan(r interface{ Scan(...any) error }, a *Announcement) error {
	return r.Scan(&a.ID, &a.Title, &a.Body, &a.Severity, &a.InstituteIDs, &a.StartsAt, &a.EndsAt, &a.CreatedAt)
}

func query(ctx context.Context, tx pgx.Tx, where, lock string, args ...any) ([]Announcement, error) {
	rows, err := tx.Query(ctx, `SELECT `+columns+` FROM platform_announcements `+where+` ORDER BY starts_at DESC, id `+lock, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		var a Announcement
		if err := scan(rows, &a); err != nil {
			return nil, err
		}
		if a.InstituteIDs == nil {
			a.InstituteIDs = []string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// List returns every notice, newest first, including ended and future ones.
func (s Service) List(ctx context.Context) ([]Announcement, error) {
	var out []Announcement
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = query(ctx, tx, ``, ``)
		return err
	})
	return out, err
}

// Create broadcasts a notice.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Announcement, error) {
	var errs crud.FieldErrors
	in.Title, in.Body = strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	errs.Required("title", "a title", in.Title, 120)
	errs.Required("body", "the notice text", in.Body, 2000)
	if in.Severity == "" {
		in.Severity = "info"
	}
	if in.Severity != "info" && in.Severity != "warning" && in.Severity != "critical" {
		errs.Add("severity", "invalid_severity", "Choose info, warning or critical.")
	}
	if in.StartsAt.IsZero() {
		in.StartsAt = s.now()
	}
	switch {
	case in.EndsAt.IsZero() || !in.EndsAt.After(in.StartsAt):
		errs.Add("endsAt", "invalid_end", "The end must be after the start.")
	case in.EndsAt.Sub(in.StartsAt) > MaxDuration:
		errs.Add("endsAt", "too_long", "A notice can run for at most 90 days.")
	case !in.EndsAt.After(s.now()):
		errs.Add("endsAt", "in_past", "The end must be in the future.")
	}
	ids := make([]string, 0, len(in.InstituteIDs))
	seen := map[string]bool{}
	for _, id := range in.InstituteIDs {
		u, err := uuid.Parse(id)
		if err != nil {
			errs.Add("instituteIds", "invalid_institute", "An institute id is not valid.")
			break
		}
		if !seen[u.String()] {
			seen[u.String()] = true
			ids = append(ids, u.String())
		}
	}
	if len(ids) > 200 {
		errs.Add("instituteIds", "too_many", "Choose at most 200 institutes.")
	}
	if err := errs.OrNil(); err != nil {
		return Announcement{}, err
	}
	var out Announcement
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if len(ids) > 0 {
			var known int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM tenants WHERE id = ANY($1::uuid[])`, ids).Scan(&known); err != nil {
				return err
			}
			if known != len(ids) {
				return crud.FieldErrors{{Field: "instituteIds", Code: "unknown_institute", Message: "An institute in the list does not exist."}}
			}
		}
		err := scan(tx.QueryRow(ctx, `INSERT INTO platform_announcements (title, body, severity, institute_ids, starts_at, ends_at, created_by)
			VALUES ($1, $2, $3, $4::uuid[], $5, $6, NULLIF($7, '')::uuid) RETURNING `+columns,
			in.Title, in.Body, in.Severity, ids, in.StartsAt, in.EndsAt, a.UserID), &out)
		if err != nil {
			return err
		}
		return audit.RecordPlatform(ctx, tx, a, "", audit.Entry{Action: "sad_announcements.create", ResourceType: "platform_announcement", ResourceID: out.ID, After: out})
	})
	return out, err
}

// Delete withdraws a notice at once.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return ErrNotFound
	}
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		list, err := query(ctx, tx, `WHERE id = $1::uuid`, `FOR UPDATE`, id)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM platform_announcements WHERE id = $1::uuid`, id); err != nil {
			return err
		}
		return audit.RecordPlatform(ctx, tx, a, "", audit.Entry{Action: "sad_announcements.delete", ResourceType: "platform_announcement", ResourceID: id, Before: list[0]})
	})
}

func getMaintenance(ctx context.Context, tx pgx.Tx, lock bool) (Maintenance, error) {
	var m Maintenance
	q := `SELECT enabled, message, eta, updated_at FROM platform_maintenance`
	if lock {
		q += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, q).Scan(&m.Enabled, &m.Message, &m.ETA, &m.UpdatedAt)
	return m, err
}

// State returns the maintenance state. The API layer calls it before every institute write and treats an error as
// "in maintenance" (fail closed).
func (s Service) State(ctx context.Context) (Maintenance, error) {
	var m Maintenance
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		m, err = getMaintenance(ctx, tx, false)
		return err
	})
	return m, err
}

// SetMaintenance turns maintenance mode on or off. An ETA must be in the future when switching on.
func (s Service) SetMaintenance(ctx context.Context, a audit.Actor, in MaintenanceInput) (Maintenance, error) {
	var errs crud.FieldErrors
	in.Message = strings.TrimSpace(in.Message)
	if len([]rune(in.Message)) > 500 {
		errs.Add("message", "too_long", "Keep the message under 500 characters.")
	}
	if in.Enabled && in.ETA != nil && !in.ETA.After(s.now()) {
		errs.Add("eta", "in_past", "The expected finish time must be in the future.")
	}
	if !in.Enabled {
		in.ETA = nil
	}
	if err := errs.OrNil(); err != nil {
		return Maintenance{}, err
	}
	var out Maintenance
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		before, err := getMaintenance(ctx, tx, true)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `UPDATE platform_maintenance SET enabled = $1, message = $2, eta = $3, updated_by = NULLIF($4, '')::uuid, updated_at = now()
			RETURNING enabled, message, eta, updated_at`, in.Enabled, in.Message, in.ETA, a.UserID).Scan(&out.Enabled, &out.Message, &out.ETA, &out.UpdatedAt); err != nil {
			return err
		}
		return audit.RecordPlatform(ctx, tx, a, "", audit.Entry{Action: "sad_maintenance.set", ResourceType: "platform_maintenance", ResourceID: "platform", Before: before, After: out})
	})
	return out, err
}

// Config is what a client at one institute's address shows.
type Config struct {
	Maintenance   Maintenance
	Announcements []Announcement
}

// ConfigFor returns the maintenance state and the notices live now that target institute tenantID.
func (s Service) ConfigFor(ctx context.Context, tenantID string) (Config, error) {
	var c Config
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if c.Maintenance, err = getMaintenance(ctx, tx, false); err != nil {
			return err
		}
		c.Announcements, err = query(ctx, tx, `WHERE starts_at <= $1 AND ends_at > $1 AND (institute_ids = '{}' OR $2::uuid = ANY(institute_ids))`, ``, s.now(), tenantID)
		return err
	})
	return c, err
}
