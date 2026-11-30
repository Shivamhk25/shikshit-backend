package dutyrosters_test

import (
	"fmt"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutyrosters"
)

func s(v string) *string { return &v }
func n(v int) *int       { return &v }

const typeID = "6f1c2f0e-3b7a-4f6e-9d55-0d1c3b2a1e10"
const staffID = "7a1c2f0e-3b7a-4f6e-9d55-0d1c3b2a1e11"

func base(repeats string) dutyrosters.Input {
	return dutyrosters.Input{Code: "R1", Title: "Gate", DutyTypeID: typeID, Repeats: repeats, FromDate: "2026-06-01", StaffUserIds: []string{staffID}}
}

func TestRosterPatterns(t *testing.T) {
	w := base("weekly")
	w.Weekday, w.DayOfMonth = "monday", n(5)
	got, err := dutyrosters.Normalise(w)
	if err != nil || got.Weekday != "monday" || got.DayOfMonth != nil || got.Status != "active" {
		t.Fatalf("weekly: %+v %v", got, err)
	}
	m := base("monthly")
	m.Weekday, m.DayOfMonth = "friday", n(31)
	if got, err := dutyrosters.Normalise(m); err != nil || got.Weekday != "" || *got.DayOfMonth != 31 {
		t.Errorf("monthly: %+v %v", got, err)
	}
	d := base("daily")
	d.UntilDate, d.StartTime, d.EndTime = s("2026-06-01"), s("07:30"), s("08:00")
	if got, err := dutyrosters.Normalise(d); err != nil || got.Weekday != "" || got.DayOfMonth != nil {
		t.Errorf("daily ending on its first day: %+v %v", got, err)
	}
}

func TestRosterRules(t *testing.T) {
	mut := func(repeats string, f func(*dutyrosters.Input)) dutyrosters.Input {
		in := base(repeats)
		f(&in)
		return in
	}
	for name, in := range map[string]dutyrosters.Input{
		"weekly without weekday": base("weekly"),
		"weekly bad weekday":     mut("weekly", func(i *dutyrosters.Input) { i.Weekday = "funday" }),
		"monthly without day":    base("monthly"),
		"monthly day 0":          mut("monthly", func(i *dutyrosters.Input) { i.DayOfMonth = n(0) }),
		"monthly day 32":         mut("monthly", func(i *dutyrosters.Input) { i.DayOfMonth = n(32) }),
		"unknown repeat":         base("yearly"),
		"until before from":      mut("daily", func(i *dutyrosters.Input) { i.UntilDate = s("2026-05-31") }),
		"bad from date":          mut("daily", func(i *dutyrosters.Input) { i.FromDate = "2026-02-30" }),
		"no from date":           mut("daily", func(i *dutyrosters.Input) { i.FromDate = "" }),
		"ends before starts":     mut("daily", func(i *dutyrosters.Input) { i.StartTime, i.EndTime = s("09:00"), s("08:00") }),
		"start only":             mut("daily", func(i *dutyrosters.Input) { i.StartTime = s("09:00") }),
		"no duty type":           mut("daily", func(i *dutyrosters.Input) { i.DutyTypeID = "" }),
		"no code":                mut("daily", func(i *dutyrosters.Input) { i.Code = " " }),
		"no title":               mut("daily", func(i *dutyrosters.Input) { i.Title = "" }),
		"bad status":             mut("daily", func(i *dutyrosters.Input) { i.Status = "closed" }),
	} {
		if _, err := dutyrosters.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRosterStaffList(t *testing.T) {
	second := "8b1c2f0e-3b7a-4f6e-9d55-0d1c3b2a1e12"
	many := make([]string, dutyrosters.MaxStaff+1)
	for i := range many {
		many[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
	}
	with := func(status string, staff ...string) dutyrosters.Input {
		in := base("daily")
		in.Status, in.StaffUserIds = status, staff
		return in
	}
	for name, in := range map[string]dutyrosters.Input{
		"an active roster with nobody": with("active"),
		"the same person twice":        with("active", staffID, second, staffID),
		"51 people":                    with("active", many...),
	} {
		if _, err := dutyrosters.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := dutyrosters.Normalise(with("active", many[:dutyrosters.MaxStaff]...)); err != nil {
		t.Errorf("50 people refused: %v", err)
	}
	if _, err := dutyrosters.Normalise(with("inactive")); err != nil {
		t.Errorf("an inactive roster may have nobody yet: %v", err)
	}
	in := with("active", " "+staffID+" ", second)
	got, err := dutyrosters.Normalise(in)
	if err != nil || got.StaffUserIds[0] != staffID || got.StaffUserIds[1] != second {
		t.Errorf("order and trimming: %v %v", got.StaffUserIds, err)
	}
	if in.StaffUserIds[0] != " "+staffID+" " {
		t.Errorf("Normalise changed the caller's list")
	}
}
