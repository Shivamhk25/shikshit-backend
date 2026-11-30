package capture

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrLocked is returned when a save reaches a locked day and the caller may not change locked days.
var ErrLocked = errors.New("capture: the day is locked")

// ErrSchoolWideOnly is returned when a caller limited to class sections tries to change the lock settings.
var ErrSchoolWideOnly = errors.New("capture: only a school-wide grant may change this")

// Settings say when a day's attendance locks: at CutoffTime (HH:MM, India time) LockAfterDays after the day.
type Settings struct {
	CutoffTime    string
	LockAfterDays int
	UpdatedAt     *time.Time
}

// Rights are what the caller's permissions allow; the API fills them in.
type Rights struct{ Create, Edit bool }

// mayChangeLocked: a school-wide holder of edit (not a grant limited to class sections, such as a teacher's).
func mayChangeLocked(ctx context.Context, r Rights) bool {
	_, limited := scope.ClassSections(ctx)
	return r.Edit && !limited
}

// lockOf says whether the day is locked now and when it locks (or locked).
func lockOf(ctx context.Context, tx pgx.Tx, date string) (bool, time.Time, error) {
	var locked bool
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT now() >= t, t FROM (
		SELECT (($1::date + COALESCE(MAX(s.lock_after_days), 0)) + COALESCE(MAX(s.cutoff_time), '23:59'::time)) AT TIME ZONE 'Asia/Kolkata' AS t
		FROM attendance_settings s) x`, date).Scan(&locked, &at)
	return locked, at, err
}

func readSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	out := Settings{CutoffTime: "23:59"}
	err := tx.QueryRow(ctx, `SELECT to_char(cutoff_time, 'HH24:MI'), lock_after_days, updated_at FROM attendance_settings`).Scan(&out.CutoffTime, &out.LockAfterDays, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return out, err
}

// GetSettings returns the institute's lock settings (the default when never set).
func (s Service) GetSettings(ctx context.Context) (Settings, error) {
	var out Settings
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = readSettings(ctx, tx)
		return err
	})
	return out, err
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// SaveSettings changes when days lock. Only a school-wide grant may do it.
func (s Service) SaveSettings(ctx context.Context, a audit.Actor, in Settings) (Settings, error) {
	if _, limited := scope.ClassSections(ctx); limited {
		return Settings{}, ErrSchoolWideOnly
	}
	in.CutoffTime = strings.TrimSpace(in.CutoffTime)
	var fe crud.FieldErrors
	if !hhmm.MatchString(in.CutoffTime) {
		fe.Add("cutoffTime", "invalid_time", "Enter the time as HH:MM, for example 11:00.")
	}
	if in.LockAfterDays < 0 || in.LockAfterDays > 60 {
		fe.Add("lockAfterDays", "out_of_range", "Enter between 0 and 60 days.")
	}
	if err := fe.OrNil(); err != nil {
		return Settings{}, err
	}
	var out Settings
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if _, err := tx.Exec(ctx, `INSERT INTO attendance_settings (tenant_id, cutoff_time, lock_after_days, updated_by) VALUES ($1, $2::time, $3, $4::uuid)
			ON CONFLICT (tenant_id) DO UPDATE SET cutoff_time = EXCLUDED.cutoff_time, lock_after_days = EXCLUDED.lock_after_days, updated_by = EXCLUDED.updated_by`,
			tn.ID, in.CutoffTime, in.LockAfterDays, a.UserID); err != nil {
			return err
		}
		if out, err = readSettings(ctx, tx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "attendance_settings.update", ResourceType: "attendance_settings",
			Before: map[string]any{"cutoffTime": before.CutoffTime, "lockAfterDays": before.LockAfterDays}, After: map[string]any{"cutoffTime": out.CutoffTime, "lockAfterDays": out.LockAfterDays}})
	})
	return out, err
}
