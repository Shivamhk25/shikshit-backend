package entranceexammappings

import (
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

func ptr[T any](v T) *T { return &v }

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// ageCases are whole completed months between a date of birth and a date, around month ends and leap days.
var ageCases = []struct {
	dob, on string
	months  int
}{
	{"2020-06-15", "2020-06-15", 0},
	{"2020-06-15", "2020-07-14", 0},
	{"2020-06-15", "2020-07-15", 1},
	{"2020-06-15", "2026-06-14", 71},
	{"2020-06-15", "2026-06-15", 72},
	// born on the 31st: a month without a 31st completes on the 1st of the next month
	{"2021-01-31", "2021-02-28", 0},
	{"2021-01-31", "2021-03-01", 1},
	{"2021-01-31", "2021-03-30", 1},
	{"2021-01-31", "2021-03-31", 2},
	{"2021-03-31", "2021-04-30", 0},
	{"2021-03-31", "2021-05-01", 1},
	// born on the 30th and the 29th, measured at the end of February
	{"2021-01-30", "2021-02-28", 0},
	{"2021-01-30", "2021-03-01", 1},
	{"2020-01-29", "2020-02-28", 0},
	{"2020-01-29", "2020-02-29", 1},
	{"2021-01-29", "2021-02-28", 0},
	{"2021-01-29", "2021-03-01", 1},
	// born on a leap day: a year is completed on 1 March in other years, on 29 February in leap years
	{"2020-02-29", "2021-02-28", 11},
	{"2020-02-29", "2021-03-01", 12},
	{"2020-02-29", "2024-02-28", 47},
	{"2020-02-29", "2024-02-29", 48},
	{"2020-02-29", "2026-03-01", 72},
	// born on 28 February in a leap year, measured on the leap day
	{"2019-02-28", "2020-02-28", 12},
	{"2020-02-28", "2020-02-29", 0},
	// a typical cut-off: six years as on 31 March
	{"2020-03-31", "2026-03-31", 72},
	{"2020-04-01", "2026-03-31", 71},
	// across year ends
	{"2019-12-31", "2020-01-31", 1},
	{"2019-12-31", "2020-01-30", 0},
}

func TestAgeInMonthsCountsWholeCompletedMonths(t *testing.T) {
	for _, c := range ageCases {
		if got := AgeInMonths(day(t, c.dob), day(t, c.on)); got != c.months {
			t.Errorf("AgeInMonths(%s, %s) = %d, want %d", c.dob, c.on, got, c.months)
		}
	}
}

// The function counts as PostgreSQL's age() does, so EXM-09 may filter applicants in SQL with the same answer.
func TestAgeInMonthsAgreesWithPostgres(t *testing.T) {
	conn := dbtest.New(t).Admin(t)
	defer conn.Close(t.Context())
	for _, c := range ageCases {
		var months int
		if err := conn.QueryRow(t.Context(), `SELECT (extract(year FROM age($2::date, $1::date)) * 12 + extract(month FROM age($2::date, $1::date)))::int`, c.dob, c.on).Scan(&months); err != nil {
			t.Fatal(err)
		}
		if months != c.months {
			t.Errorf("age(%s, %s) in PostgreSQL = %d months, want %d", c.on, c.dob, months, c.months)
		}
	}
}

func TestMeetsAgeCriteria(t *testing.T) {
	on := ptr("2026-03-31")
	six, seven := ptr(72), ptr(83) // at least six years, at most six years and eleven months
	for name, c := range map[string]struct {
		dob  string
		crit AgeCriteria
		want bool
	}{
		"no criteria":                    {"2025-01-01", AgeCriteria{}, true},
		"six on the date":                {"2020-03-31", AgeCriteria{six, seven, on}, true},
		"six the day after the date":     {"2020-04-01", AgeCriteria{six, seven, on}, false},
		"oldest allowed":                 {"2019-04-01", AgeCriteria{six, seven, on}, true},
		"a day too old":                  {"2019-03-31", AgeCriteria{six, seven, on}, false},
		"only a youngest age":            {"2010-01-01", AgeCriteria{MinAgeMonths: six, AgeOnDate: on}, true},
		"only an oldest age":             {"2025-12-31", AgeCriteria{MaxAgeMonths: seven, AgeOnDate: on}, true},
		"not born on the date":           {"2026-04-01", AgeCriteria{MaxAgeMonths: seven, AgeOnDate: on}, false},
		"zero months on the birthday":    {"2026-03-31", AgeCriteria{MinAgeMonths: ptr(0), MaxAgeMonths: ptr(0), AgeOnDate: on}, true},
		"leap-day child before 1 March":  {"2020-02-29", AgeCriteria{MinAgeMonths: six, AgeOnDate: ptr("2026-02-28")}, false},
		"leap-day child on 1 March":      {"2020-02-29", AgeCriteria{MinAgeMonths: six, AgeOnDate: ptr("2026-03-01")}, true},
		"born on the 31st, end of April": {"2020-10-31", AgeCriteria{MinAgeMonths: ptr(66), AgeOnDate: ptr("2026-04-30")}, false},
	} {
		got, err := MeetsAgeCriteria(c.dob, c.crit)
		if err != nil || got != c.want {
			t.Errorf("%s: MeetsAgeCriteria = %v, %v; want %v", name, got, err, c.want)
		}
	}
	for name, c := range map[string]struct {
		dob  string
		crit AgeCriteria
	}{
		"bad date of birth": {"31/03/2020", AgeCriteria{MinAgeMonths: six, AgeOnDate: on}},
		"no date":           {"2020-03-31", AgeCriteria{MinAgeMonths: six}},
		"bad date":          {"2020-03-31", AgeCriteria{MinAgeMonths: six, AgeOnDate: ptr("2026-02-30")}},
	} {
		if _, err := MeetsAgeCriteria(c.dob, c.crit); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestNormaliseChecksTheAgeCriteria(t *testing.T) {
	ok := Input{EntranceExamID: "00000000-0000-0000-0000-000000000001", ClassID: "00000000-0000-0000-0000-000000000002"}
	with := func(min, max *int, on *string) Input {
		in := ok
		in.MinAgeMonths, in.MaxAgeMonths, in.AgeOnDate = min, max, on
		return in
	}
	for name, in := range map[string]Input{
		"no age":             ok,
		"both ages":          with(ptr(36), ptr(47), ptr("2026-03-31")),
		"equal ages":         with(ptr(72), ptr(72), ptr("2026-03-31")),
		"youngest only":      with(ptr(0), nil, ptr("2026-03-31")),
		"oldest only":        with(nil, ptr(360), ptr("2026-03-31")),
		"blank date, no age": with(nil, nil, ptr("  ")),
	} {
		if _, err := Normalise(in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		in          Input
		field, code string
	}{
		"oldest below youngest": {with(ptr(48), ptr(47), ptr("2026-03-31")), "maxAgeMonths", "below_min"},
		"no date":               {with(ptr(36), nil, nil), "ageOnDate", "required"},
		"no date, oldest":       {with(nil, ptr(36), ptr(" ")), "ageOnDate", "required"},
		"date without age":      {with(nil, nil, ptr("2026-03-31")), "ageOnDate", "without_age"},
		"bad date":              {with(ptr(36), nil, ptr("2026-02-30")), "ageOnDate", "invalid_date"},
		"negative":              {with(ptr(-1), nil, ptr("2026-03-31")), "minAgeMonths", "out_of_range"},
		"too old":               {with(nil, ptr(361), ptr("2026-03-31")), "maxAgeMonths", "out_of_range"},
	} {
		_, err := Normalise(c.in)
		var fe crud.FieldErrors
		if err != nil {
			fe, _ = err.(crud.FieldErrors)
		}
		found := false
		for _, e := range fe {
			found = found || (e.Field == c.field && e.Code == c.code)
		}
		if !found {
			t.Errorf("%s: errors = %v, want %s %s", name, err, c.field, c.code)
		}
	}
	if got, _ := Normalise(with(nil, nil, ptr(" "))); got.AgeOnDate != nil {
		t.Error("a blank date is not cleared")
	}
}
