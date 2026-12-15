package dutyrosters

import "time"

// The pure rules that turn a roster into days and people (founder answers 2026-11-30). Dates are calendar dates held
// as midnight UTC, so no time zone or daylight saving can move them.

// Horizon is how many days ahead assignments are created: today through today+Horizon.
const Horizon = 30

// Pattern is the part of a roster that decides its days.
type Pattern struct {
	Repeats    string // daily | weekly | monthly
	Weekday    string // weekly: monday ... sunday
	DayOfMonth int    // monthly: 1..31
	From       time.Time
}

// Occurrence is one day of a roster. Index counts the roster's occurrences from its first one (0), whether or not the
// day is later skipped for a holiday, so a holiday never moves the people after it.
type Occurrence struct {
	Date  time.Time
	Index int
}

// Date returns the calendar date y-m-d.
func Date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func daysIn(y int, m time.Month) int { return Date(y, m+1, 0).Day() }

func weekdayNumber(name string) time.Weekday {
	for i, w := range Weekdays {
		if w == name {
			return time.Weekday((i + 1) % 7) // Weekdays starts on monday; time.Weekday on sunday
		}
	}
	return time.Sunday
}

// Occurrences lists the days of the roster between from and to (both included), in date order, each with its index
// counted from the roster's first occurrence on or after p.From.
//
//   - daily: every day from p.From.
//   - weekly: the first Weekday on or after p.From, then every 7 days.
//   - monthly: DayOfMonth of each month from p.From's month, the first one on or after p.From. A month that does not
//     have that day (31 in April, 30 in February) has no occurrence: it is skipped and does not count in the index.
func Occurrences(p Pattern, from, to time.Time) []Occurrence {
	var out []Occurrence
	if to.Before(from) || to.Before(p.From) {
		return out
	}
	switch p.Repeats {
	case "daily", "weekly":
		step, first := 1, p.From
		if p.Repeats == "weekly" {
			step = 7
			first = p.From.AddDate(0, 0, (int(weekdayNumber(p.Weekday))-int(p.From.Weekday())+7)%7)
		}
		k := 0
		if from.After(first) {
			k = (int(from.Sub(first).Hours()/24) + step - 1) / step
		}
		for d := first.AddDate(0, 0, k*step); !d.After(to); d, k = d.AddDate(0, 0, step), k+1 {
			out = append(out, Occurrence{Date: d, Index: k})
		}
	case "monthly":
		k := 0
		for y, m := p.From.Year(), p.From.Month(); !Date(y, m, 1).After(to); y, m = nextMonth(y, m) {
			if p.DayOfMonth > daysIn(y, m) {
				continue
			}
			d := Date(y, m, p.DayOfMonth)
			if d.Before(p.From) {
				continue
			}
			if d.After(to) {
				break
			}
			if !d.Before(from) {
				out = append(out, Occurrence{Date: d, Index: k})
			}
			k++
		}
	}
	return out
}

func nextMonth(y int, m time.Month) (int, time.Month) {
	if m == time.December {
		return y + 1, time.January
	}
	return y, m + 1
}

// Rotation says which staff positions (0-based, in the roster's staff order) take occurrence number index. Each
// occurrence fills n = min(needed, total) places, and occurrence k takes positions (k*n + i) mod total for i in 0..n-1,
// so the people simply continue where the last occurrence stopped: with 3 staff and 2 places, occurrence 0 is A and B,
// occurrence 1 is C and A, occurrence 2 is B and C. The choice depends only on the index, so generating again later
// gives the same people.
func Rotation(index, needed, total int) []int {
	if total <= 0 || needed <= 0 {
		return nil
	}
	n := min(needed, total)
	out := make([]int, n)
	for i := range out {
		out[i] = (index*n + i) % total
	}
	return out
}

// Holiday is the part of a school holiday that decides whether the school is closed.
type Holiday struct {
	Start, End time.Time
	Recurring  bool // is_recurring_annual: the same month and day in every year
}

// shiftYear moves a date to another year, keeping month and day (29 February becomes 28 February in a common year).
func shiftYear(t time.Time, year int) time.Time {
	if t.Month() == time.February && t.Day() == 29 && daysIn(year, time.February) == 28 {
		return Date(year, time.February, 28)
	}
	return Date(year, t.Month(), t.Day())
}

// Closed reports whether one of the holidays covers the day. The caller passes only active, non-optional holidays. A
// recurring holiday covers the same month and day range in any year, including a range that crosses New Year.
func Closed(holidays []Holiday, day time.Time) bool {
	for _, h := range holidays {
		if !day.Before(h.Start) && !day.After(h.End) {
			return true
		}
		if !h.Recurring {
			continue
		}
		span := h.End.Sub(h.Start)
		for _, y := range []int{day.Year() - 1, day.Year()} {
			s := shiftYear(h.Start, y)
			if !day.Before(s) && !day.After(s.Add(span)) {
				return true
			}
		}
	}
	return false
}
