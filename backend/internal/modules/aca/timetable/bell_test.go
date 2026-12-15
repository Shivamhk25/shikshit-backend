package timetable_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/timetable"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Run(m)) }

var bg = context.Background()

func ip(n int) *int { return &n }

func slot(kind string, no *int, start, end string) timetable.Slot {
	return timetable.Slot{Kind: kind, PeriodNo: no, StartTime: start, EndTime: end}
}

func good() timetable.Input {
	return timetable.Input{Name: " Regular ", Weekdays: []int{5, 1, 3}, EffectiveFrom: "2026-04-01",
		Slots: []timetable.Slot{slot("period", ip(1), "08:00", "08:40"), slot("short_break", nil, "08:40", "08:50"), slot("period", ip(2), "08:50", "09:30")}}
}

func TestNormaliseKeepsAGoodScheduleAndRejectsEachBadOne(t *testing.T) {
	in, err := timetable.Normalise(good())
	if err != nil || in.Name != "Regular" || in.Status != "active" || len(in.Weekdays) != 3 || in.Weekdays[0] != 1 || in.Weekdays[2] != 5 ||
		in.Slots[2].Position != 3 {
		t.Fatalf("good = %+v, %v", in, err)
	}
	bad := map[string]func(*timetable.Input){
		"no weekday":        func(i *timetable.Input) { i.Weekdays = nil },
		"weekday 8":         func(i *timetable.Input) { i.Weekdays = []int{8} },
		"weekday twice":     func(i *timetable.Input) { i.Weekdays = []int{1, 1} },
		"end before start":  func(i *timetable.Input) { i.EffectiveTo = ptr("2026-03-01") },
		"bad date":          func(i *timetable.Input) { i.EffectiveFrom = "1 April" },
		"no name":           func(i *timetable.Input) { i.Name = " " },
		"bad status":        func(i *timetable.Input) { i.Status = "draft" },
		"no slots":          func(i *timetable.Input) { i.Slots = nil },
		"slot ends first":   func(i *timetable.Input) { i.Slots[0].EndTime = "07:00" },
		"not a time":        func(i *timetable.Input) { i.Slots[0].StartTime = "8am" },
		"slots overlap":     func(i *timetable.Input) { i.Slots[1].StartTime = "08:30" },
		"out of order":      func(i *timetable.Input) { i.Slots[2].StartTime, i.Slots[2].EndTime = "07:00", "07:30" },
		"period 13":         func(i *timetable.Input) { i.Slots[2].PeriodNo = ip(13) },
		"period repeats":    func(i *timetable.Input) { i.Slots[2].PeriodNo = ip(1) },
		"period falls":      func(i *timetable.Input) { i.Slots[0].PeriodNo = ip(3) },
		"period without no": func(i *timetable.Input) { i.Slots[0].PeriodNo = nil },
		"break with no":     func(i *timetable.Input) { i.Slots[1].PeriodNo = ip(9) },
		"unknown kind":      func(i *timetable.Input) { i.Slots[1].Kind = "nap" },
		"only breaks":       func(i *timetable.Input) { i.Slots = i.Slots[1:2] },
		"label too long":    func(i *timetable.Input) { i.Slots[1].Label = ptr(strings.Repeat("x", 51)) },
		"division not uuid": func(i *timetable.Input) { i.DivisionID = ptr("x") },
		"41 slots":          func(i *timetable.Input) { i.Slots = append(i.Slots, make([]timetable.Slot, 38)...) },
	}
	for name, mutate := range bad {
		in := good()
		in.Slots = append([]timetable.Slot(nil), in.Slots...)
		mutate(&in)
		if _, err := timetable.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func ptr(s string) *string { return &s }

// TestTheDatabaseHoldsTheStorageRules: each rule below is refused by the table itself, not only by the service.
func TestTheDatabaseHoldsTheStorageRules(t *testing.T) {
	d := dbtest.New(t)
	adm := d.Admin(t)
	defer adm.Close(bg)
	var a, b, divB, schedA string
	for i, code := range []string{"ta", "tb"} {
		var id string
		if err := adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ($1::text, $1::text) RETURNING id::text`, code).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			a = id
		} else {
			b = id
		}
	}
	if err := adm.QueryRow(bg, `INSERT INTO school_divisions (tenant_id, code, name) VALUES ($1, 'S', 'Senior') RETURNING id::text`, b).Scan(&divB); err != nil {
		t.Fatal(err)
	}
	const sched = `INSERT INTO timetable_bell_schedules (tenant_id, division_id, name, weekdays, effective_from, effective_to) VALUES ($1, $2, $3, $4, '2026-04-01', $5) RETURNING id::text`
	mk := func(tenant string, div *string, name string, days []int16, to *string) (string, error) {
		var id string
		err := adm.QueryRow(bg, sched, tenant, div, name, days, to).Scan(&id)
		return id, err
	}
	var err error
	if schedA, err = mk(a, nil, "Regular", []int16{1, 2}, nil); err != nil {
		t.Fatal(err)
	}
	fails := func(name, constraint string, err error) {
		t.Helper()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) {
			t.Errorf("%s: want a database refusal (%s), got %v", name, constraint, err)
			return
		}
		if constraint != "" && pg.ConstraintName != constraint && !strings.Contains(pg.Message, constraint) {
			t.Errorf("%s: refused by %q, want %q", name, pg.ConstraintName, constraint)
		}
	}

	// schedule rules
	_, err = mk(a, nil, "REGULAR", []int16{3}, nil)
	fails("same name in the same division, any case", "timetable_bell_schedules_name_uq", err)
	_, err = mk(a, nil, "Other", []int16{}, nil)
	fails("no weekday", "weekdays", err)
	_, err = mk(a, nil, "Other", []int16{8}, nil)
	fails("weekday 8", "weekdays", err)
	_, err = mk(a, nil, "Other", []int16{1}, ptr("2026-03-31"))
	fails("ends before it starts", "timetable_bell_schedules_dates_ck", err)
	_, err = mk(a, &divB, "Other", []int16{1}, nil)
	fails("another institute's division", "timetable_bell_schedules_tenant_id_division_id_fkey", err)
	if _, err = mk(a, nil, "Summer", []int16{1}, nil); err != nil {
		t.Errorf("a second schedule with another name: %v", err)
	}

	// slot rules
	const ins = `INSERT INTO timetable_bell_slots (tenant_id, schedule_id, position, kind, period_no, start_time, end_time) VALUES ($1, $2, $3, $4, $5, $6, $7)`
	put := func(tenant, sc string, pos int, kind string, no *int, start, end string) error {
		_, err := adm.Exec(bg, ins, tenant, sc, pos, kind, no, start, end)
		return err
	}
	if err := put(a, schedA, 1, "period", ip(1), "08:00", "08:40"); err != nil {
		t.Fatal(err)
	}
	fails("same position", "timetable_bell_slots_position_uq", put(a, schedA, 1, "lunch", nil, "10:00", "10:30"))
	fails("same period number", "timetable_bell_slots_period_uq", put(a, schedA, 2, "period", ip(1), "09:00", "09:40"))
	fails("period without a number", "timetable_bell_slots_period_ck", put(a, schedA, 2, "period", nil, "09:00", "09:40"))
	fails("break with a number", "timetable_bell_slots_period_ck", put(a, schedA, 2, "lunch", ip(2), "10:00", "10:30"))
	fails("period 13", "period_no", put(a, schedA, 2, "period", ip(13), "09:00", "09:40"))
	fails("end equals start", "timetable_bell_slots_times_ck", put(a, schedA, 2, "lunch", nil, "10:00", "10:00"))
	fails("not a time", "end_time", put(a, schedA, 2, "lunch", nil, "08:00", "26:00"))
	fails("unknown kind", "kind", put(a, schedA, 2, "lunch ", nil, "10:00", "10:30"))
	fails("a slot for another institute's schedule", "timetable_bell_slots_tenant_id_schedule_id_fkey", put(b, schedA, 3, "lunch", nil, "10:00", "10:30"))
	if err := put(a, schedA, 2, "lunch", nil, "10:00", "10:30"); err != nil {
		t.Errorf("a valid break: %v", err)
	}

	// row-level security: the API's role sees and writes only its own institute
	app := d.App(t)
	defer app.Close(bg)
	tx, err := app.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(bg)
	if _, err := tx.Exec(bg, `SELECT set_config('app.tenant_id', $1, true)`, b); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(bg, `SELECT count(*) FROM timetable_bell_schedules`).Scan(&n); err != nil || n != 0 {
		t.Errorf("institute B sees %d schedules of A (err %v)", n, err)
	}
	if err := tx.QueryRow(bg, `SELECT count(*) FROM timetable_bell_slots`).Scan(&n); err != nil || n != 0 {
		t.Errorf("institute B sees %d slots of A (err %v)", n, err)
	}
	sp, _ := tx.Begin(bg)
	_, err = sp.Exec(bg, `INSERT INTO timetable_bell_schedules (tenant_id, name, weekdays, effective_from) VALUES ($1, 'Intruder', '{1}', '2026-04-01')`, a)
	if err == nil {
		t.Error("institute B wrote a schedule into institute A")
	}
	_ = sp.Rollback(bg)
}
