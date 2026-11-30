package studentfeeelections

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Election scopes a school can choose (tenants.settings.feeElectionScope; absent means year).
const (
	ScopeYear     = "year"
	ScopeSchedule = "schedule"
)

// Settings is the school's election scope, and whether it can still change (it cannot once elections exist).
type Settings struct {
	ElectionScope string
	Locked        bool
}

func scopeOf(ctx context.Context, tx pgx.Tx) (string, error) {
	var v string
	err := tx.QueryRow(ctx, `SELECT COALESCE(settings->>'feeElectionScope', 'year') FROM tenants WHERE id = app_current_tenant()`).Scan(&v)
	return v, err
}

func settingsIn(ctx context.Context, tx pgx.Tx) (Settings, error) {
	var st Settings
	var err error
	if st.ElectionScope, err = scopeOf(ctx, tx); err != nil {
		return st, err
	}
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM student_fee_elections WHERE deleted_at IS NULL)`).Scan(&st.Locked)
	return st, err
}

// Settings returns the school's election scope.
func (s Service) Settings(ctx context.Context) (Settings, error) {
	var st Settings
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		st, err = settingsIn(ctx, tx)
		return err
	})
	return st, err
}

// SetScope changes the school's election scope. Choosing the current one is a no-op; another one is refused while
// the school has elections (elections_exist).
func (s Service) SetScope(ctx context.Context, a audit.Actor, scope string) (Settings, error) {
	var errs crud.FieldErrors
	errs.Choice("electionScope", scope, ScopeYear, ScopeSchedule)
	if err := errs.OrNil(); err != nil {
		return Settings{}, err
	}
	var st Settings
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := scopeOf(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT set_fee_election_scope($1)`, scope); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Message == "elections_exist" {
				return crud.FieldErrors{{Field: "electionScope", Code: "elections_exist", Message: "Elections are already recorded, so this can no longer change."}}
			}
			return err
		}
		if st, err = settingsIn(ctx, tx); err != nil {
			return err
		}
		if before == scope {
			return nil
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "fee_settings.election_scope", ResourceType: "institute",
			Before: map[string]any{"electionScope": before}, After: map[string]any{"electionScope": scope}})
	})
	return st, err
}
