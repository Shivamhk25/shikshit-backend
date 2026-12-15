package dutyrosters

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/colleagues"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Generation of duty assignments from a roster (founder answers 2026-11-30). A roster creates assignments from today to
// today+Horizon, inside its own dates, on the days of its pattern, skipping school closures unless it includes closed
// days; the people come from Rotation. Saving a roster replaces its future assignments, and TopUpAll adds the newly
// reachable days every hour with the maintenance loop, which is a no-op until the local date changes.

// Result counts what one generation changed.
type Result struct {
	Created int `json:"created"`
	Removed int `json:"removed"`
	// SkippedLeft counts places left empty because the person on the roster is no longer an active staff member. Their
	// rotation places are not given to anyone else, so the others keep their days.
	SkippedLeft int `json:"skippedLeft"`
}

const dateKey = "2006-01-02"

// The audit action of a generation: after = the Result.
const generateAction = "duty_roster.generate"

// rosterRow is what generation needs of a roster and its duty type.
type rosterRow struct {
	pattern       Pattern
	until         *time.Time
	start, end    *string
	includeClosed bool
	active        bool
	dutyTypeID    string
	needed        int
}

func loadRoster(ctx context.Context, tx pgx.Tx, id string) (rosterRow, bool, error) {
	var r rosterRow
	var weekday *string
	var dom *int
	var status string
	// SKIP LOCKED: if another server is generating this roster right now, leave it to them
	err := tx.QueryRow(ctx, `SELECT r.repeats, r.weekday, r.day_of_month, r.from_date, r.until_date, r.start_time, r.end_time,
			r.include_closed_days, r.status, r.duty_type_id::text, t.staff_needed
		FROM duty_rosters r JOIN duty_types t ON t.tenant_id = r.tenant_id AND t.id = r.duty_type_id
		WHERE r.id = $1::uuid AND r.deleted_at IS NULL FOR UPDATE OF r SKIP LOCKED`, id).Scan(
		&r.pattern.Repeats, &weekday, &dom, &r.pattern.From, &r.until, &r.start, &r.end, &r.includeClosed, &status, &r.dutyTypeID, &r.needed)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if weekday != nil {
		r.pattern.Weekday = *weekday
	}
	if dom != nil {
		r.pattern.DayOfMonth = *dom
	}
	r.active = status == "active"
	return r, err == nil, err
}

// today is the institute's local date, from its time zone setting (Asia/Kolkata unless the institute changed it).
func today(ctx context.Context, tx pgx.Tx, now time.Time) (time.Time, error) {
	var zone string
	if err := tx.QueryRow(ctx, `SELECT timezone FROM tenants WHERE id = app_current_tenant()`).Scan(&zone); err != nil {
		return time.Time{}, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		if loc, err = time.LoadLocation("Asia/Kolkata"); err != nil {
			loc = time.FixedZone("IST", 5*3600+1800)
		}
	}
	n := now.In(loc)
	return Date(n.Year(), n.Month(), n.Day()), nil
}

// removeFuture soft-deletes the roster's assignments from today on that are still scheduled and were never changed by
// hand. Past ones, ones with another status and ones a person edited or deleted stay as they are.
func removeFuture(ctx context.Context, tx pgx.Tx, rosterID string, day time.Time) (int, error) {
	tag, err := tx.Exec(ctx, `UPDATE duty_assignments SET deleted_at = now()
		WHERE roster_id = $1::uuid AND deleted_at IS NULL AND duty_date >= $2 AND status = 'scheduled' AND NOT edited_by_hand`, rosterID, day)
	return int(tag.RowsAffected()), err
}

// fill creates the missing assignments of an active roster for today..today+Horizon. A day keeps the places already
// taken by this roster's live rows, by rows a person deleted by hand and by rows with another status; only the places
// left over are filled, from the rotation's people who do not already hold one, so a hand change is never undone.
func fill(ctx context.Context, tx pgx.Tx, rosterID string, r rosterRow, day time.Time) (created, skippedLeft int, err error) {
	from, to := day, day.AddDate(0, 0, Horizon)
	if r.pattern.From.After(from) {
		from = r.pattern.From
	}
	if r.until != nil && r.until.Before(to) {
		to = *r.until
	}
	occ := Occurrences(r.pattern, from, to)
	if len(occ) == 0 {
		return 0, 0, nil
	}
	var staff []string
	rows, err := tx.Query(ctx, `SELECT staff_user_id::text FROM duty_roster_staff WHERE roster_id = $1::uuid ORDER BY position`, rosterID)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		staff = append(staff, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(staff) == 0 {
		return 0, 0, err
	}
	present := map[string]bool{}
	rows, err = tx.Query(ctx, `SELECT u.id::text FROM users u WHERE u.id = ANY($1::uuid[]) AND `+colleagues.Predicate, staff)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		present[id] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, 0, err
	}
	var closures []Holiday
	if !r.includeClosed {
		rows, err = tx.Query(ctx, `SELECT start_date, end_date, is_recurring_annual FROM holidays
			WHERE deleted_at IS NULL AND status = 'active' AND NOT is_optional`)
		if err != nil {
			return 0, 0, err
		}
		for rows.Next() {
			var h Holiday
			if err = rows.Scan(&h.Start, &h.End, &h.Recurring); err != nil {
				rows.Close()
				return 0, 0, err
			}
			closures = append(closures, h)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return 0, 0, err
		}
	}
	taken := map[string]map[string]bool{} // by date, formatted 2006-01-02
	rows, err = tx.Query(ctx, `SELECT duty_date, staff_user_id::text FROM duty_assignments
		WHERE roster_id = $1::uuid AND duty_date BETWEEN $2 AND $3 AND (deleted_at IS NULL OR edited_by_hand)`, rosterID, from, to)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var d time.Time
		var id string
		if err = rows.Scan(&d, &id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		k := d.Format(dateKey)
		if taken[k] == nil {
			taken[k] = map[string]bool{}
		}
		taken[k][id] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, 0, err
	}

	var dates []time.Time
	var who []string
	for _, o := range occ {
		if !r.includeClosed && Closed(closures, o.Date) {
			continue
		}
		held := taken[o.Date.Format(dateKey)]
		places := min(r.needed, len(staff)) - len(held)
		for _, pos := range Rotation(o.Index, r.needed, len(staff)) {
			id := staff[pos]
			if places <= 0 {
				break
			}
			if held[id] {
				continue
			}
			if !present[id] {
				skippedLeft++
				places--
				continue
			}
			dates, who = append(dates, o.Date), append(who, id)
			places--
		}
	}
	if len(dates) == 0 {
		return 0, skippedLeft, nil
	}
	// the unique index makes this safe to repeat and safe when two servers run it at once
	tag, err := tx.Exec(ctx, `INSERT INTO duty_assignments (tenant_id, duty_date, duty_type_id, staff_user_id, start_time, end_time, status, roster_id)
		SELECT app_current_tenant(), x.d, $1::uuid, x.s, $2, $3, 'scheduled', $4::uuid FROM unnest($5::date[], $6::uuid[]) AS x(d, s)
		ON CONFLICT (tenant_id, roster_id, duty_date, staff_user_id) WHERE deleted_at IS NULL AND roster_id IS NOT NULL DO NOTHING`,
		r.dutyTypeID, r.start, r.end, rosterID, dates, who)
	return int(tag.RowsAffected()), skippedLeft, err
}

// generate brings a roster's future assignments in line with the roster. With replace the future scheduled,
// never-hand-edited ones are removed first (the roster was created or changed); without it only missing ones are added
// (the periodic top-up). The audit entry is written when the change is a person's (always) or when something changed.
func generate(ctx context.Context, tx pgx.Tx, actor audit.Actor, rosterID string, now time.Time, replace, always bool) (Result, error) {
	var res Result
	r, ok, err := loadRoster(ctx, tx, rosterID)
	if err != nil || !ok {
		return res, err
	}
	day, err := today(ctx, tx, now)
	if err != nil {
		return res, err
	}
	if replace {
		if res.Removed, err = removeFuture(ctx, tx, rosterID, day); err != nil {
			return res, err
		}
	}
	if r.active {
		if res.Created, res.SkippedLeft, err = fill(ctx, tx, rosterID, r, day); err != nil {
			return res, err
		}
	}
	if always || res.Created+res.Removed > 0 {
		err = audit.Record(ctx, tx, actor, audit.Entry{Action: generateAction, ResourceType: "duty_roster", ResourceID: rosterID, After: res})
	}
	return res, err
}

// removeAll is generate for a roster that is being deleted: its future generated assignments go and nothing is added.
func removeAll(ctx context.Context, tx pgx.Tx, actor audit.Actor, rosterID string, now time.Time) error {
	day, err := today(ctx, tx, now)
	if err != nil {
		return err
	}
	n, err := removeFuture(ctx, tx, rosterID, day)
	if err != nil {
		return err
	}
	return audit.Record(ctx, tx, actor, audit.Entry{Action: generateAction, ResourceType: "duty_roster", ResourceID: rosterID, After: Result{Removed: n}})
}

// SystemActor is who the periodic top-up acts as in the audit trail.
var SystemActor = audit.Actor{Source: "job", System: true}

// TopUpAll adds the missing assignments of every active roster of every institute that is onboarding or live, and
// returns how many it created. It needs a platform-tier connection only to list the institutes; each roster is then
// handled in its own transaction bound to its institute, so row-level security applies to everything it reads and
// writes. It is idempotent, and safe when several servers run it at once: a roster another server holds is skipped and
// the unique index stops duplicates. A failing roster does not stop the others; the errors are returned together.
func TopUpAll(ctx context.Context, db tenancy.Beginner, now time.Time) (int, error) {
	var tenants []string
	err := tenancy.WithTx(ctx, db, "", tenancy.TierPlatform, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM tenants WHERE deleted_at IS NULL AND status IN ('onboarding', 'live') ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			tenants = append(tenants, id)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	var errs []error
	created := 0
	for _, tid := range tenants {
		tctx := tenancy.WithTenant(ctx, tenancy.Tenant{ID: tid})
		var rosters []string
		err := tenancy.WithTx(tctx, db, tid, tenancy.TierTenant, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id::text FROM duty_rosters WHERE status = 'active' AND deleted_at IS NULL ORDER BY id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return err
				}
				rosters = append(rosters, id)
			}
			return rows.Err()
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, id := range rosters {
			var res Result
			err := tenancy.WithTx(tctx, db, tid, tenancy.TierTenant, func(ctx context.Context, tx pgx.Tx) error {
				res, err = generate(ctx, tx, SystemActor, id, now, false, false)
				return err
			})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			created += res.Created
		}
	}
	return created, errors.Join(errs...)
}
