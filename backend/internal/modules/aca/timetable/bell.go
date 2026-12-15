// Package timetable implements ACA-04 Timetable Planner storage. This file is step 1 of the design note
// (docs/engineering/timetable-design.md): bell schedules, the shape of a school day per division. Rules (founder
// defaults Q2 to Q4):
//   - division_id null is the institute default; a division has at most one active schedule in force for a weekday on
//     any date (409 schedule_overlap), checked under an advisory lock;
//   - a schedule has 1 to 7 ISO weekdays and 1 to 40 slots in time order that do not overlap, at most 12 periods
//     (period_no 1..12, unique, rising through the day); lengths may differ per slot;
//   - slots are replaced as a whole with the schedule; every change is audited with before and after.
package timetable

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the schedule does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Slot kinds.
var slotKinds = []string{"period", "short_break", "lunch", "assembly", "other"}

var timeRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Slot is one period or break of the day.
type Slot struct {
	Position  int     `json:"position"`
	Kind      string  `json:"kind"`
	PeriodNo  *int    `json:"periodNo"`
	Label     *string `json:"label"`
	StartTime string  `json:"startTime"`
	EndTime   string  `json:"endTime"`
}

// Schedule is a bell schedule as the API shows it.
type Schedule struct {
	ID, Name, Status, EffectiveFrom string
	DivisionID, DivisionName        *string
	EffectiveTo                     *string
	Weekdays                        []int
	Slots                           []Slot
	CreatedAt, UpdatedAt            time.Time
}

// Input is what create and replace accept. Slot positions are set from the order sent.
type Input struct {
	DivisionID    *string
	Name          string
	Weekdays      []int
	EffectiveFrom string
	EffectiveTo   *string
	Status        string
	Slots         []Slot
}

// Filter narrows a list. DivisionID "default" means the institute default.
type Filter struct{ DivisionID, Status string }

// Service reads and writes bell schedules.
type Service struct{ DB tenancy.Beginner }

func validDate(s string) bool { _, err := time.Parse(crud.DateLayout, s); return err == nil }

// Normalise trims and validates a schedule on its own; rules that need other records are in check.
func Normalise(in Input) (Input, error) {
	var fe crud.FieldErrors
	in.Name, in.EffectiveFrom, in.Status = strings.TrimSpace(in.Name), strings.TrimSpace(in.EffectiveFrom), strings.TrimSpace(in.Status)
	in.DivisionID, in.EffectiveTo = crud.TrimPtr(in.DivisionID), crud.TrimPtr(in.EffectiveTo)
	if in.Status == "" {
		in.Status = "active"
	}
	fe.Required("name", "name", in.Name, 100)
	fe.Choice("status", in.Status, "active", "inactive")
	if in.DivisionID != nil && !refs.IsUUID(*in.DivisionID) {
		fe.Add("divisionId", "not_found", "This division does not exist.")
	}
	seen := map[int]bool{}
	for _, d := range in.Weekdays {
		switch {
		case d < 1 || d > 7:
			fe.Add("weekdays", "out_of_range", "Weekdays are 1 (Monday) to 7 (Sunday).")
		case seen[d]:
			fe.Add("weekdays", "duplicate", "A weekday is listed twice.")
		}
		seen[d] = true
	}
	if len(in.Weekdays) == 0 {
		fe.Add("weekdays", "required", "Choose at least one weekday.")
	}
	sort.Ints(in.Weekdays)
	fromOK := validDate(in.EffectiveFrom)
	if !fromOK {
		fe.Add("effectiveFrom", "invalid_date", "Enter the date as YYYY-MM-DD.")
	}
	if in.EffectiveTo != nil {
		switch {
		case !validDate(*in.EffectiveTo):
			fe.Add("effectiveTo", "invalid_date", "Enter the date as YYYY-MM-DD.")
		case fromOK && *in.EffectiveTo < in.EffectiveFrom:
			fe.Add("effectiveTo", "before_start", "The end date cannot be before the start date.")
		}
	}
	in.Slots = normaliseSlots(&fe, in.Slots)
	return in, fe.OrNil()
}

func normaliseSlots(fe *crud.FieldErrors, slots []Slot) []Slot {
	if len(slots) == 0 || len(slots) > 40 {
		fe.Add("slots", "invalid_count", "Send between 1 and 40 slots.")
		return slots
	}
	out := make([]Slot, len(slots))
	periods, lastPeriod, prevEnd := 0, 0, ""
	for i, s := range slots {
		f := func(name string) string { return fmt.Sprintf("slots[%d].%s", i, name) }
		s.Position, s.Label = i+1, crud.TrimPtr(s.Label)
		s.Kind, s.StartTime, s.EndTime = strings.TrimSpace(s.Kind), strings.TrimSpace(s.StartTime), strings.TrimSpace(s.EndTime)
		fe.Choice(f("kind"), s.Kind, slotKinds...)
		fe.Optional(f("label"), "label", s.Label, 50)
		startOK, endOK := timeRE.MatchString(s.StartTime), timeRE.MatchString(s.EndTime)
		if !startOK {
			fe.Add(f("startTime"), "invalid_time", "Enter the time as HH:MM.")
		}
		if !endOK {
			fe.Add(f("endTime"), "invalid_time", "Enter the time as HH:MM.")
		}
		if startOK && endOK && s.EndTime <= s.StartTime {
			fe.Add(f("endTime"), "before_start", "The end must be after the start.")
		}
		if startOK && prevEnd != "" && s.StartTime < prevEnd {
			fe.Add(f("startTime"), "overlap", "This slot starts before the previous one ends; list slots in time order.")
		}
		if endOK {
			prevEnd = s.EndTime
		}
		switch {
		case s.Kind == "period":
			periods++
			if s.PeriodNo == nil || *s.PeriodNo < 1 || *s.PeriodNo > 12 {
				fe.Add(f("periodNo"), "out_of_range", "A period needs a number from 1 to 12.")
			} else if *s.PeriodNo <= lastPeriod {
				fe.Add(f("periodNo"), "not_rising", "Period numbers must rise through the day without repeating.")
			} else {
				lastPeriod = *s.PeriodNo
			}
		case s.PeriodNo != nil:
			fe.Add(f("periodNo"), "not_a_period", "Only a period has a period number.")
		}
		out[i] = s
	}
	if periods == 0 {
		fe.Add("slots", "no_period", "A schedule needs at least one period.")
	}
	return out
}

const columns = `s.id::text, s.division_id::text, d.name, s.name, s.weekdays, s.effective_from::text, s.effective_to::text, s.status, s.created_at, s.updated_at`
const from = ` FROM timetable_bell_schedules s LEFT JOIN school_divisions d ON d.tenant_id = s.tenant_id AND d.id = s.division_id`

func scan(r pgx.Row) (Schedule, error) {
	var s Schedule
	var days []int16
	err := r.Scan(&s.ID, &s.DivisionID, &s.DivisionName, &s.Name, &days, &s.EffectiveFrom, &s.EffectiveTo, &s.Status, &s.CreatedAt, &s.UpdatedAt)
	for _, d := range days {
		s.Weekdays = append(s.Weekdays, int(d))
	}
	s.Slots = []Slot{}
	return s, err
}

func loadSlots(ctx context.Context, tx pgx.Tx, ids []string) (map[string][]Slot, error) {
	rows, err := tx.Query(ctx, `SELECT schedule_id::text, position, kind, period_no, label, start_time, end_time
		FROM timetable_bell_slots WHERE schedule_id::text = ANY($1) ORDER BY schedule_id, position`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Slot{}
	for rows.Next() {
		var id string
		var sl Slot
		var pos int16
		var pn *int16
		if err := rows.Scan(&id, &pos, &sl.Kind, &pn, &sl.Label, &sl.StartTime, &sl.EndTime); err != nil {
			return nil, err
		}
		sl.Position = int(pos)
		if pn != nil {
			n := int(*pn)
			sl.PeriodNo = &n
		}
		out[id] = append(out[id], sl)
	}
	return out, rows.Err()
}

// List returns one page, newest effective date first.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Schedule], error) {
	out := crud.Page[Schedule]{Items: []Schedule{}, Page: q.Page, Size: q.Size}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		where, args := ` WHERE s.deleted_at IS NULL`, []any{}
		switch {
		case f.DivisionID == "default":
			where += ` AND s.division_id IS NULL`
		case f.DivisionID != "":
			args = append(args, f.DivisionID)
			where += fmt.Sprintf(` AND s.division_id::text = $%d`, len(args))
		}
		if f.Status != "" {
			args = append(args, f.Status)
			where += fmt.Sprintf(` AND s.status = $%d`, len(args))
		}
		if err := tx.QueryRow(ctx, `SELECT count(*)`+from+where, args...).Scan(&out.Total); err != nil {
			return err
		}
		args = append(args, q.Size, q.Offset())
		rows, err := tx.Query(ctx, `SELECT `+columns+from+where+fmt.Sprintf(` ORDER BY s.effective_from DESC, s.name, s.id LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			sc, err := scan(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, sc)
			ids = append(ids, sc.ID)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		slots, err := loadSlots(ctx, tx, ids)
		for i := range out.Items {
			if sl := slots[out.Items[i].ID]; sl != nil {
				out.Items[i].Slots = sl
			}
		}
		return err
	})
	return out, err
}

func find(ctx context.Context, tx pgx.Tx, id string, lock bool) (Schedule, error) {
	q := `SELECT ` + columns + from + ` WHERE s.id::text = $1 AND s.deleted_at IS NULL`
	if lock {
		q += ` FOR UPDATE OF s`
	}
	sc, err := scan(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return sc, ErrNotFound
	}
	if err != nil {
		return sc, err
	}
	slots, err := loadSlots(ctx, tx, []string{id})
	if sl := slots[id]; sl != nil {
		sc.Slots = sl
	}
	return sc, err
}

// Get returns one schedule with its slots.
func (s Service) Get(ctx context.Context, id string) (Schedule, error) {
	var out Schedule
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = find(ctx, tx, id, false)
		return err
	})
	return out, err
}

// check runs the rules that need other records, inside the write transaction. self is the schedule being replaced.
func check(ctx context.Context, tx pgx.Tx, self string, in Input) error {
	div := ""
	if in.DivisionID != nil {
		div = *in.DivisionID
	}
	// one writer at a time per division, so two requests cannot both pass the overlap check
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('timetable_bell:' || current_setting('app.tenant_id') || ':' || $1))`, div); err != nil {
		return err
	}
	var fe crud.FieldErrors
	if in.DivisionID != nil {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM school_divisions WHERE id::text = $1 AND deleted_at IS NULL`, *in.DivisionID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			fe.Add("divisionId", "not_found", "This division does not exist.")
		}
	}
	var taken int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM timetable_bell_schedules WHERE deleted_at IS NULL AND id::text <> $1
		AND division_id::text IS NOT DISTINCT FROM $2 AND lower(name) = lower($3)`, self, in.DivisionID, in.Name).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		fe.Add("name", "duplicate", "This division already has a schedule with this name.")
	}
	if err := fe.OrNil(); err != nil {
		return err
	}
	if in.Status != "active" {
		return nil
	}
	days := weekdaysArg(in.Weekdays)
	var other string
	err := tx.QueryRow(ctx, `SELECT name FROM timetable_bell_schedules
		WHERE deleted_at IS NULL AND status = 'active' AND id::text <> $1 AND division_id::text IS NOT DISTINCT FROM $2
		  AND weekdays && $3::smallint[]
		  AND daterange(effective_from, effective_to, '[]') && daterange($4::date, $5::date, '[]')
		ORDER BY effective_from LIMIT 1`, self, in.DivisionID, days, in.EffectiveFrom, in.EffectiveTo).Scan(&other)
	if err == nil {
		return resource.ConflictError{Code: "schedule_overlap", Message: "The schedule \"" + other + "\" already covers one of these weekdays on these dates for this division."}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

func snapshot(s Schedule) map[string]any {
	return map[string]any{"divisionId": s.DivisionID, "name": s.Name, "weekdays": s.Weekdays, "effectiveFrom": s.EffectiveFrom,
		"effectiveTo": s.EffectiveTo, "status": s.Status, "slots": s.Slots}
}

func writeSlots(ctx context.Context, tx pgx.Tx, tenantID, id string, slots []Slot) error {
	for _, sl := range slots {
		if _, err := tx.Exec(ctx, `INSERT INTO timetable_bell_slots (tenant_id, schedule_id, position, kind, period_no, label, start_time, end_time)
			VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8)`, tenantID, id, sl.Position, sl.Kind, sl.PeriodNo, sl.Label, sl.StartTime, sl.EndTime); err != nil {
			return err
		}
	}
	return nil
}

// uniqueName turns the name index's violation (two writers racing past check) into the same field error.
func uniqueName(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "timetable_bell_schedules_name_uq" {
		return crud.FieldErrors{{Field: "name", Code: "duplicate", Message: "This division already has a schedule with this name."}}
	}
	return err
}

// Create adds a schedule with its slots.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Schedule, error) {
	in, err := Normalise(in)
	if err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := check(ctx, tx, "", in); err != nil {
			return err
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO timetable_bell_schedules (tenant_id, division_id, name, weekdays, effective_from, effective_to, status, created_by, updated_by)
			VALUES ($1, $2::uuid, $3, $4::smallint[], $5::date, $6::date, $7, $8::uuid, $8::uuid) RETURNING id::text`,
			tn.ID, in.DivisionID, in.Name, weekdaysArg(in.Weekdays), in.EffectiveFrom, in.EffectiveTo, in.Status, a.UserID).Scan(&id); err != nil {
			return err
		}
		if err := writeSlots(ctx, tx, tn.ID, id, in.Slots); err != nil {
			return err
		}
		var err error
		if out, err = find(ctx, tx, id, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "timetable_bell_schedules.create", ResourceType: "timetable_bell_schedule", ResourceID: id, After: snapshot(out)})
	})
	return out, uniqueName(err)
}

// Update replaces a schedule's fields and its whole slot list.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Schedule, error) {
	in, err := Normalise(in)
	if err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := find(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := check(ctx, tx, id, in); err != nil {
			return err
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		if _, err := tx.Exec(ctx, `UPDATE timetable_bell_schedules SET division_id = $2::uuid, name = $3, weekdays = $4::smallint[], effective_from = $5::date,
			effective_to = $6::date, status = $7, updated_by = $8::uuid WHERE id::text = $1`,
			id, in.DivisionID, in.Name, weekdaysArg(in.Weekdays), in.EffectiveFrom, in.EffectiveTo, in.Status, a.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM timetable_bell_slots WHERE schedule_id::text = $1`, id); err != nil {
			return err
		}
		if err := writeSlots(ctx, tx, tn.ID, id, in.Slots); err != nil {
			return err
		}
		if out, err = find(ctx, tx, id, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "timetable_bell_schedules.update", ResourceType: "timetable_bell_schedule", ResourceID: id, Before: snapshot(before), After: snapshot(out)})
	})
	return out, uniqueName(err)
}

// Delete soft-deletes a schedule.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := find(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE timetable_bell_schedules SET deleted_at = now(), updated_by = $2::uuid WHERE id::text = $1`, id, a.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "timetable_bell_schedules.delete", ResourceType: "timetable_bell_schedule", ResourceID: id, Before: snapshot(before)})
	})
}

func weekdaysArg(days []int) []int16 {
	out := make([]int16, len(days))
	for i, d := range days {
		out[i] = int16(d)
	}
	return out
}
