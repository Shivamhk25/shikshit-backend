package dutyrosters_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutyrosters"
)

func d(y int, m time.Month, day int) time.Time { return dutyrosters.Date(y, m, day) }

// days renders occurrences as "2026-06-01#0" (date#index) for short comparisons.
func days(occ []dutyrosters.Occurrence) string {
	var out []string
	for _, o := range occ {
		out = append(out, fmt.Sprintf("%s#%d", o.Date.Format("2006-01-02"), o.Index))
	}
	return strings.Join(out, " ")
}

func TestDailyOccurrencesCountFromTheRostersFirstDay(t *testing.T) {
	p := dutyrosters.Pattern{Repeats: "daily", From: d(2026, 5, 29)}
	// a window that starts later keeps the index of the roster's own count: 29 May is 0, so 1 June is 3
	if got := days(dutyrosters.Occurrences(p, d(2026, 6, 1), d(2026, 6, 3))); got != "2026-06-01#3 2026-06-02#4 2026-06-03#5" {
		t.Errorf("daily = %s", got)
	}
	// nothing before the roster starts
	if got := days(dutyrosters.Occurrences(p, d(2026, 5, 20), d(2026, 5, 30))); got != "2026-05-29#0 2026-05-30#1" {
		t.Errorf("daily window before the start = %s", got)
	}
	if got := dutyrosters.Occurrences(p, d(2026, 5, 1), d(2026, 5, 28)); len(got) != 0 {
		t.Errorf("window ending before the roster starts = %v", got)
	}
}

func TestWeeklyOccurrencesStartOnTheFirstMatchingWeekday(t *testing.T) {
	// 2026-06-03 is a Wednesday: the first Monday on or after it is 8 June
	p := dutyrosters.Pattern{Repeats: "weekly", Weekday: "monday", From: d(2026, 6, 3)}
	if got := days(dutyrosters.Occurrences(p, d(2026, 6, 1), d(2026, 6, 30))); got != "2026-06-08#0 2026-06-15#1 2026-06-22#2 2026-06-29#3" {
		t.Errorf("weekly = %s", got)
	}
	// a window that starts mid-way keeps the count
	if got := days(dutyrosters.Occurrences(p, d(2026, 6, 16), d(2026, 6, 30))); got != "2026-06-22#2 2026-06-29#3" {
		t.Errorf("weekly later window = %s", got)
	}
	// the roster's own start day counts when it matches (1 June 2026 is a Monday); Sunday works too
	if got := days(dutyrosters.Occurrences(dutyrosters.Pattern{Repeats: "weekly", Weekday: "monday", From: d(2026, 6, 1)}, d(2026, 6, 1), d(2026, 6, 8))); got != "2026-06-01#0 2026-06-08#1" {
		t.Errorf("weekly on the start day = %s", got)
	}
	if got := days(dutyrosters.Occurrences(dutyrosters.Pattern{Repeats: "weekly", Weekday: "sunday", From: d(2026, 6, 1)}, d(2026, 6, 1), d(2026, 6, 14))); got != "2026-06-07#0 2026-06-14#1" {
		t.Errorf("weekly sunday = %s", got)
	}
}

func TestMonthlyOccurrencesSkipMonthsWithoutTheDay(t *testing.T) {
	// the 31st: April, June, September and November do not have it; those months have no occurrence and are not counted
	p := dutyrosters.Pattern{Repeats: "monthly", DayOfMonth: 31, From: d(2026, 3, 1)}
	if got := days(dutyrosters.Occurrences(p, d(2026, 3, 1), d(2026, 8, 31))); got != "2026-03-31#0 2026-05-31#1 2026-07-31#2 2026-08-31#3" {
		t.Errorf("monthly 31 = %s", got)
	}
	// the 30th skips February; a roster that starts after the day in its first month begins the month after
	p = dutyrosters.Pattern{Repeats: "monthly", DayOfMonth: 30, From: d(2026, 1, 31)}
	if got := days(dutyrosters.Occurrences(p, d(2026, 1, 1), d(2026, 4, 30))); got != "2026-03-30#0 2026-04-30#1" {
		t.Errorf("monthly 30 from 31 Jan = %s", got)
	}
	// a window inside the year keeps the roster's count and does not need to walk the whole history
	p = dutyrosters.Pattern{Repeats: "monthly", DayOfMonth: 15, From: d(2025, 1, 1)}
	if got := days(dutyrosters.Occurrences(p, d(2026, 6, 1), d(2026, 7, 1))); got != "2026-06-15#17" {
		t.Errorf("monthly later window = %s", got)
	}
	// leap February has a 29th
	p = dutyrosters.Pattern{Repeats: "monthly", DayOfMonth: 29, From: d(2028, 1, 1)}
	if got := days(dutyrosters.Occurrences(p, d(2028, 2, 1), d(2028, 3, 31))); got != "2028-02-29#1 2028-03-29#2" {
		t.Errorf("monthly 29 in a leap year = %s", got)
	}
}

func TestRotationContinuesWhereTheLastDayStopped(t *testing.T) {
	cases := []struct {
		index, needed, total int
		want                 []int
	}{
		{0, 1, 3, []int{0}}, {1, 1, 3, []int{1}}, {3, 1, 3, []int{0}}, // one place: A B C A
		{0, 2, 3, []int{0, 1}}, {1, 2, 3, []int{2, 0}}, {2, 2, 3, []int{1, 2}}, {3, 2, 3, []int{0, 1}}, // two places of three
		{0, 5, 2, []int{0, 1}}, {7, 5, 2, []int{0, 1}}, // more places than people: everyone, every time
		{4, 3, 3, []int{0, 1, 2}},
	}
	for _, c := range cases {
		if got := dutyrosters.Rotation(c.index, c.needed, c.total); !slices.Equal(got, c.want) {
			t.Errorf("Rotation(%d, %d, %d) = %v, want %v", c.index, c.needed, c.total, got, c.want)
		}
	}
	if dutyrosters.Rotation(0, 1, 0) != nil {
		t.Errorf("an empty list rotates to nobody")
	}
}

func TestClosedDays(t *testing.T) {
	hs := []dutyrosters.Holiday{
		{Start: d(2026, 8, 15), End: d(2026, 8, 15)},                  // one day, this year only
		{Start: d(2026, 10, 20), End: d(2026, 10, 24)},                // a week
		{Start: d(2024, 1, 26), End: d(2024, 1, 26), Recurring: true}, // Republic Day: every year
		{Start: d(2025, 12, 30), End: d(2026, 1, 2), Recurring: true}, // crosses New Year
		{Start: d(2024, 2, 29), End: d(2024, 2, 29), Recurring: true}, // leap day
	}
	for _, c := range []struct {
		day    time.Time
		closed bool
	}{
		{d(2026, 8, 15), true}, {d(2026, 8, 14), false}, {d(2027, 8, 15), false}, // not recurring
		{d(2026, 10, 20), true}, {d(2026, 10, 22), true}, {d(2026, 10, 24), true}, {d(2026, 10, 25), false},
		{d(2026, 1, 26), true}, {d(2031, 1, 26), true}, {d(2020, 1, 26), true}, {d(2026, 1, 27), false}, // recurring, any year
		{d(2026, 12, 31), true}, {d(2027, 1, 2), true}, {d(2027, 1, 3), false}, {d(2026, 12, 29), false}, // across New Year
		{d(2028, 2, 29), true}, {d(2027, 2, 28), true}, {d(2027, 3, 1), false}, // a leap day falls on 28 February in a common year
	} {
		if got := dutyrosters.Closed(hs, c.day); got != c.closed {
			t.Errorf("Closed(%s) = %v, want %v", c.day.Format("2006-01-02"), got, c.closed)
		}
	}
}
