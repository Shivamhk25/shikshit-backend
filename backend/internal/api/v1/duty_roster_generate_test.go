package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutyrosters"
)

// The tests here cover the founder's rules of 2026-11-30 for rosters that create duty assignments. The clock is fixed at
// Monday 1 June 2026, 11:30 in India, so "today" is 2026-06-01 and the horizon ends on 2026-07-01.
var dutyClockNow = time.Date(2026, 6, 1, 6, 0, 0, 0, time.UTC)

func dutyClock() time.Time { return dutyClockNow }

// dutyTypeNeeding adds a duty type that needs the given number of people at a time.
func (s accessStack) dutyTypeNeeding(t *testing.T, tok, code, staffType string, needed int) string {
	t.Helper()
	r := s.call("POST", "/duty-types", tok, fmt.Sprintf(`{"code":"%s","name":"Duty %s","staffType":"%s","staffNeeded":%d}`, code, code, staffType, needed))
	if r.Code != http.StatusCreated {
		t.Fatalf("add duty type %s = %d %s", code, r.Code, r.Body)
	}
	return decode[struct{ ID string }](t, r).ID
}

// rosterJSON builds a roster body; extra is more JSON members such as `"weekday":"monday"`.
func rosterJSON(code, typeID, repeats, from string, staff []string, extra string) string {
	b := `{"code":"` + code + `","title":"Roster ` + code + `","dutyTypeId":"` + typeID + `","repeats":"` + repeats + `","fromDate":"` + from + `","staffUserIds":[`
	if len(staff) > 0 {
		b += `"` + strings.Join(staff, `","`) + `"`
	}
	b += `]`
	if extra != "" {
		b += "," + extra
	}
	return b + "}"
}

func (s accessStack) makeRoster(t *testing.T, tok, body string) string {
	t.Helper()
	r := s.call("POST", "/duty-rosters", tok, body)
	if r.Code != http.StatusCreated {
		t.Fatalf("create roster = %d %s\n%s", r.Code, r.Body, body)
	}
	return decode[struct{ ID string }](t, r).ID
}

type genRow struct {
	ID, Date, Who, Status string
	Edited                bool
}

// generated returns the live assignments a roster made, by date and person.
func (s accessStack) generated(t *testing.T, rosterID string) []genRow {
	t.Helper()
	rows, err := s.adm.Query(bg, `SELECT a.id::text, a.duty_date::text, u.username, a.status, a.edited_by_hand FROM duty_assignments a
		JOIN users u ON u.id = a.staff_user_id WHERE a.roster_id = $1 AND a.deleted_at IS NULL ORDER BY a.duty_date, u.username`, rosterID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []genRow
	for rows.Next() {
		var g genRow
		if err := rows.Scan(&g.ID, &g.Date, &g.Who, &g.Status, &g.Edited); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

// plan renders rows as "06-01 ann, 06-01 bob" for short comparisons (the year is always 2026 here).
func plan(rs []genRow) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Date[5:]+" "+r.Who)
	}
	return strings.Join(out, ", ")
}

func (s accessStack) onDate(t *testing.T, rosterID, date string) []genRow {
	t.Helper()
	var out []genRow
	for _, r := range s.generated(t, rosterID) {
		if r.Date == date {
			out = append(out, r)
		}
	}
	return out
}

type generateAudit struct {
	Actor, Source    string
	Created, Removed int
	HasActorID       bool
}

// generateAudits lists the roster's generation entries in the audit trail, oldest first.
func (s accessStack) generateAudits(t *testing.T, rosterID string) []generateAudit {
	t.Helper()
	rows, err := s.adm.Query(bg, `SELECT actor_type, source, (after->>'created')::int, (after->>'removed')::int, actor_id IS NOT NULL
		FROM audit_log WHERE action = 'duty_roster.generate' AND resource_id = $1 ORDER BY id`, rosterID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []generateAudit
	for rows.Next() {
		var g generateAudit
		if err := rows.Scan(&g.Actor, &g.Source, &g.Created, &g.Removed, &g.HasActorID); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

func (s accessStack) year(t *testing.T, tenant string) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'Y', '2026-27', '2026-04-01', '2027-03-31') RETURNING id::text`, tenant).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (s accessStack) holiday(t *testing.T, tenant, year, start, end string, optional, recurring bool, status string, deleted bool) {
	t.Helper()
	if _, err := s.adm.Exec(bg, `INSERT INTO holidays (tenant_id, year_id, title, holiday_type, start_date, end_date, is_optional, is_recurring_annual, status, deleted_at)
		VALUES ($1, $2, 'Closed', 'school', $3::date, $4::date, $5, $6, $7, CASE WHEN $8::boolean THEN now() END)`, tenant, year, start, end, optional, recurring, status, deleted); err != nil {
		t.Fatal(err)
	}
}

// TestRosterCreatesAssignmentsWithRotationAndHorizon: saving a roster creates its assignments from today to 30 days
// ahead, inside its own dates, on the days of its pattern; staff take turns by the roster's own count of days.
func TestRosterCreatesAssignmentsWithRotationAndHorizon(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	ann, _ := s.dutyUser(t, "ann", "")
	bob, _ := s.dutyUser(t, "bob", "")
	cat, _ := s.dutyUser(t, "cat", "")
	two := s.dutyTypeNeeding(t, pria, "TWO", "any", 2)
	one := s.dutyTypeNeeding(t, pria, "ONE", "any", 1)
	five := s.dutyTypeNeeding(t, pria, "FIVE", "any", 5)

	// daily from 25 May: 1 June is the roster's 8th day (index 7); two places of three people
	daily := s.makeRoster(t, pria, rosterJSON("D1", two, "daily", "2026-05-25", []string{ann, bob, cat}, ""))
	rows := s.generated(t, daily)
	if len(rows) != 62 {
		t.Errorf("daily roster made %d assignments, want 31 days x 2 places", len(rows))
	}
	if rows[0].Date != "2026-06-01" || rows[len(rows)-1].Date != "2026-07-01" {
		t.Errorf("window = %s .. %s, want today .. today+30", rows[0].Date, rows[len(rows)-1].Date)
	}
	for date, want := range map[string]string{
		"2026-06-01": "06-01 ann, 06-01 cat", // index 7: positions 14 and 15 mod 3 = cat, ann
		"2026-06-02": "06-02 bob, 06-02 cat", // index 8: bob, cat
		"2026-06-03": "06-03 ann, 06-03 bob", // index 9: ann, bob
	} {
		if got := plan(s.onDate(t, daily, date)); got != want {
			t.Errorf("%s = %q, want %q", date, got, want)
		}
	}

	// more places than people: both of them, every time; weekly keeps the pattern's weekday and the roster's times
	weekly := s.makeRoster(t, pria, rosterJSON("W1", five, "weekly", "2026-06-01", []string{ann, bob}, `"weekday":"monday","startTime":"07:30","endTime":"08:15"`))
	if got := plan(s.generated(t, weekly)); got != "06-01 ann, 06-01 bob, 06-08 ann, 06-08 bob, 06-15 ann, 06-15 bob, 06-22 ann, 06-22 bob, 06-29 ann, 06-29 bob" {
		t.Errorf("weekly = %s", got)
	}
	var start, end string
	if err := s.adm.QueryRow(bg, `SELECT start_time, end_time FROM duty_assignments WHERE roster_id = $1 LIMIT 1`, weekly).Scan(&start, &end); err != nil || start != "07:30" || end != "08:15" {
		t.Errorf("times copied from the roster = %q-%q %v", start, end, err)
	}

	// monthly: a month without the day has none (30 June is inside the window, the 31st is in no month of it)
	if got := plan(s.generated(t, s.makeRoster(t, pria, rosterJSON("M31", one, "monthly", "2026-06-01", []string{ann}, `"dayOfMonth":31`)))); got != "" {
		t.Errorf("monthly on the 31st = %q, want nothing (June has 30 days, 31 July is past the window)", got)
	}
	if got := plan(s.generated(t, s.makeRoster(t, pria, rosterJSON("M30", one, "monthly", "2026-06-01", []string{ann}, `"dayOfMonth":30`)))); got != "06-30 ann" {
		t.Errorf("monthly on the 30th = %q", got)
	}
	// 1st of the month from 2 May: 1 June is the first occurrence, 1 July the second
	if got := plan(s.generated(t, s.makeRoster(t, pria, rosterJSON("M1", one, "monthly", "2026-05-02", []string{ann, bob}, `"dayOfMonth":1`)))); got != "06-01 ann, 07-01 bob" {
		t.Errorf("monthly on the 1st = %q", got)
	}

	// the roster's own dates bound it
	if got := len(s.generated(t, s.makeRoster(t, pria, rosterJSON("U1", one, "daily", "2026-06-01", []string{ann}, `"untilDate":"2026-06-03"`)))); got != 3 {
		t.Errorf("until 3 June made %d", got)
	}
	later := s.generated(t, s.makeRoster(t, pria, rosterJSON("F1", one, "daily", "2026-06-20", []string{ann}, "")))
	if len(later) != 12 || later[0].Date != "2026-06-20" {
		t.Errorf("a roster starting on 20 June made %d from %s", len(later), later[0].Date)
	}

	// the entity and the filter
	r := s.call("GET", "/duty-assignments?rosterId="+weekly, pria, "")
	got := decode[struct {
		Items []struct {
			RosterID     *string
			EditedByHand bool
		}
		Page struct{ Total int }
	}](t, r)
	if got.Page.Total != 10 || got.Items[0].RosterID == nil || *got.Items[0].RosterID != weekly || got.Items[0].EditedByHand {
		t.Errorf("filter by rosterId = %+v", got)
	}
	// the roster entity names its staff in order
	ros := decode[struct {
		Staff []struct {
			UserID, Name string
			Position     int
		}
	}](t, s.call("GET", "/duty-rosters/"+daily, pria, ""))
	if len(ros.Staff) != 3 || ros.Staff[0].UserID != ann || ros.Staff[0].Name != "ann" || ros.Staff[0].Position != 1 || ros.Staff[2].Name != "cat" || ros.Staff[2].Position != 3 {
		t.Errorf("staff = %+v", ros.Staff)
	}
}

// TestRosterSkipsSchoolClosures: an active, non-optional holiday of this institute closes the school, once or every
// year; optional, inactive, deleted and other schools' holidays do not. A skipped day still counts in the rotation.
func TestRosterSkipsSchoolClosures(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	ann, _ := s.dutyUser(t, "ann", "")
	bob, _ := s.dutyUser(t, "bob", "")
	cat, _ := s.dutyUser(t, "cat", "")
	year := s.year(t, s.tenantID)
	rival := s.dutyRival(t)
	s.holiday(t, s.tenantID, year, "2026-06-02", "2026-06-03", false, false, "active", false) // closed
	s.holiday(t, s.tenantID, year, "2026-06-05", "2026-06-05", true, false, "active", false)  // optional: open
	s.holiday(t, s.tenantID, year, "2026-06-06", "2026-06-06", false, false, "inactive", false)
	s.holiday(t, s.tenantID, year, "2024-06-10", "2024-06-10", false, true, "active", false)  // every 10 June: closed in 2026
	s.holiday(t, s.tenantID, year, "2026-06-08", "2026-06-08", false, false, "active", true)  // deleted
	s.holiday(t, s.tenantID, year, "2025-06-09", "2025-06-09", false, false, "active", false) // last year's, not recurring
	s.holiday(t, rival, s.year(t, rival), "2026-06-11", "2026-06-11", false, false, "active", false)

	typ := s.dutyTypeNeeding(t, pria, "ONE", "any", 1)
	closed := s.makeRoster(t, pria, rosterJSON("C1", typ, "daily", "2026-06-01", []string{ann, bob, cat}, `"untilDate":"2026-06-12"`))
	// 2 and 3 June (closed) and 10 June (recurring) are skipped; nobody after them moves up a turn
	want := "06-01 ann, 06-04 ann, 06-05 bob, 06-06 cat, 06-07 ann, 06-08 bob, 06-09 cat, 06-11 bob, 06-12 cat"
	if got := plan(s.generated(t, closed)); got != want {
		t.Errorf("with closures\n got  %s\n want %s", got, want)
	}
	open := s.makeRoster(t, pria, rosterJSON("C2", typ, "daily", "2026-06-01", []string{ann, bob, cat}, `"untilDate":"2026-06-12","includeClosedDays":true`))
	if rows := s.generated(t, open); len(rows) != 12 || plan(s.onDate(t, open, "2026-06-02")) != "06-02 bob" || plan(s.onDate(t, open, "2026-06-10")) != "06-10 ann" {
		t.Errorf("includeClosedDays made %d rows: %s", len(rows), plan(rows))
	}
}

// TestRosterRegenerationLeavesProtectedAssignmentsAlone: saving a roster again replaces only its future, scheduled,
// never-hand-edited assignments. Past ones, ones with another status, ones changed through the API and ones a person
// deleted stay as they are, and a deleted one is not made again.
func TestRosterRegenerationLeavesProtectedAssignmentsAlone(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	ann, _ := s.dutyUser(t, "ann", "")
	bob, _ := s.dutyUser(t, "bob", "")
	typ := s.dutyTypeNeeding(t, pria, "ONE", "any", 1)
	roster := s.makeRoster(t, pria, rosterJSON("R1", typ, "daily", "2026-05-30", []string{ann, bob}, ""))
	byDate := func(date string) genRow {
		t.Helper()
		rs := s.onDate(t, roster, date)
		if len(rs) != 1 {
			t.Fatalf("%s has %d assignments", date, len(rs))
		}
		return rs[0]
	}
	edited, done, plain := byDate("2026-06-02"), byDate("2026-06-03"), byDate("2026-06-05")
	// a refused change (here: someone who is not a user) does not take the assignment away from the roster, even though the
	// flag is set before the checks run
	bad := `{"dutyDate":"2026-06-02","dutyTypeId":"` + typ + `","staffUserId":"00000000-0000-4000-8000-000000000000"}`
	if r := s.call("PUT", "/duty-assignments/"+edited.ID, pria, bad); r.Code != http.StatusBadRequest {
		t.Fatalf("bad change = %d", r.Code)
	}
	if byDate("2026-06-02").Edited {
		t.Errorf("a refused change marked the assignment edited")
	}
	good := `{"dutyDate":"2026-06-02","dutyTypeId":"` + typ + `","staffUserId":"` + s.dutyID(t, edited.Who) + `","remarks":"swapped with the nurse"}`
	rec := s.call("PUT", "/duty-assignments/"+edited.ID, pria, good)
	if rec.Code != http.StatusOK {
		t.Fatalf("change = %d %s", rec.Code, rec.Body)
	}
	if e := decode[struct {
		EditedByHand bool
		RosterID     string
	}](t, rec); !e.EditedByHand || e.RosterID != roster {
		t.Errorf("after a change through the API = %+v", e)
	}
	if _, err := s.adm.Exec(bg, `UPDATE duty_assignments SET status = 'done' WHERE id = $1`, done.ID); err != nil {
		t.Fatal(err)
	}
	deleted := byDate("2026-06-04")
	if r := s.call("DELETE", "/duty-assignments/"+deleted.ID, pria, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", r.Code)
	}
	var yesterday string
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_assignments (tenant_id, duty_date, duty_type_id, staff_user_id, roster_id)
		VALUES ($1, '2026-05-31', $2, $3, $4) RETURNING id::text`, s.tenantID, typ, ann, roster).Scan(&yesterday); err != nil {
		t.Fatal(err)
	}

	// reverse the order of the staff: every unprotected future day is made again, with the new rotation
	put := rosterJSON("R1", typ, "daily", "2026-05-30", []string{bob, ann}, "")
	if r := s.call("PUT", "/duty-rosters/"+roster, pria, put); r.Code != http.StatusOK {
		t.Fatalf("change roster = %d %s", r.Code, r.Body)
	}
	for name, a := range map[string]genRow{"hand-edited": edited, "done": done, "past": {ID: yesterday, Date: "2026-05-31"}} {
		var live bool
		if err := s.adm.QueryRow(bg, `SELECT deleted_at IS NULL FROM duty_assignments WHERE id = $1`, a.ID).Scan(&live); err != nil || !live {
			t.Errorf("the %s assignment was removed (%v)", name, err)
		}
	}
	if got := s.onDate(t, roster, "2026-06-04"); len(got) != 0 {
		t.Errorf("an assignment a person deleted came back: %s", plan(got))
	}
	var gone bool
	if err := s.adm.QueryRow(bg, `SELECT deleted_at IS NOT NULL FROM duty_assignments WHERE id = $1`, plain.ID).Scan(&gone); err != nil || !gone {
		t.Errorf("an unprotected assignment was not replaced (%v)", err)
	}
	// 5 June is the roster's 7th day (index 6): the old order gave position 0 = ann, the new order gives bob
	if got := plan(s.onDate(t, roster, "2026-06-05")); got != "06-05 bob" || byDate("2026-06-05").ID == plain.ID {
		t.Errorf("5 June = %q after the change", got)
	}
	for date, n := range map[string]int{"2026-06-02": 1, "2026-06-03": 1, "2026-06-04": 0, "2026-06-01": 1, "2026-07-01": 1} {
		if got := len(s.onDate(t, roster, date)); got != n {
			t.Errorf("%s has %d assignments, want %d (a protected day keeps its place filled, nobody is added)", date, got, n)
		}
	}
	// one audit entry per generation: 31 days made, then 28 replaced (31 less the edited, done and deleted days)
	a := s.generateAudits(t, roster)
	if len(a) != 2 || a[0].Created != 31 || a[0].Removed != 0 || a[1].Created != 28 || a[1].Removed != 28 || a[0].Actor != "user" || !a[1].HasActorID {
		t.Errorf("generation audit = %+v", a)
	}
}

// TestRosterInactiveAndDeleteRemoveTheFuture: an inactive or deleted roster removes its future, scheduled, never-edited
// assignments and nothing else; making it active again makes them again.
func TestRosterInactiveAndDeleteRemoveTheFuture(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	ann, _ := s.dutyUser(t, "ann", "")
	typ := s.dutyTypeNeeding(t, pria, "ONE", "any", 1)
	roster := s.makeRoster(t, pria, rosterJSON("R1", typ, "daily", "2026-06-01", []string{ann}, ""))
	if got := len(s.generated(t, roster)); got != 31 {
		t.Fatalf("made %d", got)
	}
	var kept string
	if err := s.adm.QueryRow(bg, `UPDATE duty_assignments SET status = 'missed' WHERE roster_id = $1 AND duty_date = '2026-06-03' RETURNING id::text`, roster).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if r := s.call("PUT", "/duty-rosters/"+roster, pria, rosterJSON("R1", typ, "daily", "2026-06-01", []string{ann}, `"status":"inactive"`)); r.Code != http.StatusOK {
		t.Fatalf("make inactive = %d %s", r.Code, r.Body)
	}
	if got := s.generated(t, roster); len(got) != 1 || got[0].ID != kept {
		t.Errorf("inactive roster left %s, want only the missed one", plan(got))
	}
	if r := s.call("PUT", "/duty-rosters/"+roster, pria, rosterJSON("R1", typ, "daily", "2026-06-01", []string{ann}, "")); r.Code != http.StatusOK {
		t.Fatalf("make active = %d %s", r.Code, r.Body)
	}
	if got := len(s.generated(t, roster)); got != 31 {
		t.Errorf("active again: %d assignments, want 31 (30 new and the missed one)", got)
	}
	if r := s.call("DELETE", "/duty-rosters/"+roster, pria, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", r.Code)
	}
	if got := s.generated(t, roster); len(got) != 1 || got[0].ID != kept {
		t.Errorf("deleted roster left %s, want only the missed one", plan(got))
	}
	a := s.generateAudits(t, roster)
	if len(a) != 4 || a[1].Removed != 30 || a[1].Created != 0 || a[3].Removed != 30 || a[3].Created != 0 {
		t.Errorf("generation audit = %+v", a)
	}
}

// TestRosterNightlyTopUp: the periodic pass adds the days that came into reach, for every institute, adds nothing when
// run again (or by several servers at once), and records the system as the actor.
func TestRosterNightlyTopUp(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	ann, _ := s.dutyUser(t, "ann", "")
	bob, _ := s.dutyUser(t, "bob", "")
	typ := s.dutyTypeNeeding(t, pria, "ONE", "any", 1)
	roster := s.makeRoster(t, pria, rosterJSON("R1", typ, "daily", "2026-06-01", []string{ann, bob}, ""))
	idle := s.makeRoster(t, pria, rosterJSON("R2", typ, "daily", "2026-06-01", nil, `"status":"inactive"`))
	if got := len(s.generated(t, idle)); got != 0 {
		t.Fatalf("an inactive roster made %d", got)
	}

	// another institute with its own roster, staff and closure; ours has a closure too, on a day each should not feel
	rival := s.dutyRival(t)
	var rivalUser, rivalType, rivalRoster string
	for _, q := range []struct {
		dst *string
		sql string
		a   []any
	}{
		{&rivalUser, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'rann', 'Rival Ann', 'active') RETURNING id::text`, []any{rival}},
		{&rivalType, `INSERT INTO duty_types (tenant_id, code, name, staff_type) VALUES ($1, 'RT', 'Rival type', 'any') RETURNING id::text`, []any{rival}},
	} {
		if err := s.adm.QueryRow(bg, q.sql, q.a...).Scan(q.dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_rosters (tenant_id, code, title, duty_type_id, repeats, from_date) VALUES ($1, 'RR', 'Rival', $2, 'daily', '2026-06-01') RETURNING id::text`, rival, rivalType).Scan(&rivalRoster); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO duty_roster_staff (tenant_id, roster_id, position, staff_user_id) VALUES ($1, $2, 1, $3)`, rival, rivalRoster, rivalUser); err != nil {
		t.Fatal(err)
	}
	s.holiday(t, s.tenantID, s.year(t, s.tenantID), "2026-07-07", "2026-07-07", false, false, "active", false)
	s.holiday(t, rival, s.year(t, rival), "2026-07-08", "2026-07-08", false, false, "active", false)

	topUp := func(at time.Time) int {
		t.Helper()
		n, err := dutyrosters.TopUpAll(bg, s.pool, at)
		if err != nil {
			t.Fatalf("top up: %v", err)
		}
		return n
	}
	before := s.generated(t, roster)
	if n := topUp(dutyClockNow); n != 31 { // our roster is complete; the other institute's has never been generated
		t.Errorf("first pass created %d, want 31 (the other institute's roster)", n)
	}
	if n := topUp(dutyClockNow); n != 0 {
		t.Errorf("second pass created %d, want 0", n)
	}
	if after := s.generated(t, roster); plan(after) != plan(before) || after[0].ID != before[0].ID || after[30].ID != before[30].ID {
		t.Errorf("a pass with nothing to add changed the roster's assignments")
	}

	// four days later: 2 to 5 July come into reach, in each institute
	if n := topUp(dutyClockNow.AddDate(0, 0, 4)); n != 8 {
		t.Errorf("pass four days later created %d, want 4 per institute", n)
	}
	if n := topUp(dutyClockNow.AddDate(0, 0, 4)); n != 0 {
		t.Errorf("repeat pass created %d", n)
	}
	// several servers at once: 6 to 10 July, less each institute's own closure (7 July ours, 8 July theirs)
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := dutyrosters.TopUpAll(bg, s.pool, dutyClockNow.AddDate(0, 0, 9))
			if err != nil {
				t.Errorf("concurrent top up: %v", err)
			}
			mu.Lock()
			total += n
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 8 {
		t.Errorf("four servers created %d together, want 8 (4 per institute)", total)
	}
	var dup int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM (SELECT 1 FROM duty_assignments WHERE roster_id IS NOT NULL AND deleted_at IS NULL
		GROUP BY roster_id, duty_date, staff_user_id HAVING count(*) > 1) d`).Scan(&dup); err != nil || dup != 0 {
		t.Errorf("duplicate assignments: %d %v", dup, err)
	}
	ours, theirs := s.generated(t, roster), s.generated(t, rivalRoster)
	if len(ours) != 31+4+4 || len(theirs) != 31+4+4 {
		t.Errorf("rows: ours %d, theirs %d, want 39 each", len(ours), len(theirs))
	}
	if len(s.onDate(t, roster, "2026-07-07")) != 0 || len(s.onDate(t, roster, "2026-07-08")) != 1 ||
		len(s.onDate(t, rivalRoster, "2026-07-08")) != 0 || len(s.onDate(t, rivalRoster, "2026-07-07")) != 1 {
		t.Errorf("each institute follows only its own closures")
	}
	var foreign int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM duty_assignments a JOIN duty_rosters r ON r.id = a.roster_id
		WHERE a.tenant_id <> r.tenant_id OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id = a.staff_user_id AND u.tenant_id = a.tenant_id)`).Scan(&foreign); err != nil || foreign != 0 {
		t.Errorf("assignments across institutes: %d %v", foreign, err)
	}
	if n := s.dutyTotal(t, "/duty-assignments?rosterId="+rivalRoster, pria); n != 0 {
		t.Errorf("the other institute's assignments are visible: %d", n)
	}

	// the audit trail: the roster's own entry, then one system entry for each pass that added something
	a := s.generateAudits(t, roster)
	if len(a) != 3 || a[0].Actor != "user" || a[1].Actor != "system" || a[1].Source != "job" || a[1].HasActorID || a[1].Created != 4 || a[2].Created != 4 || a[2].Actor != "system" {
		t.Errorf("generation audit = %+v", a)
	}
	var rivalAudit int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND action = 'duty_roster.generate' AND actor_type = 'system'`, rival).Scan(&rivalAudit); err != nil || rivalAudit != 3 {
		t.Errorf("the other institute's audit entries = %d %v, want 3", rivalAudit, err)
	}
}

// TestRosterStaffRules: the people on a roster must be 1 to 50 different active staff whose staff type fits the duty
// type; the roster shows them in order.
func TestRosterStaffRules(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	ann, _ := s.dutyUser(t, "ann", "") // teaching
	bob, _ := s.dutyUser(t, "bob", "") // non-teaching
	cat, _ := s.dutyUser(t, "cat", "") // not set
	s.setStaffType(t, ann, "teaching")
	s.setStaffType(t, bob, "non_teaching")
	teach := s.dutyTypeNeeding(t, pria, "TEACH", "teaching", 1)
	non := s.dutyTypeNeeding(t, pria, "NON", "non_teaching", 1)
	anyone := s.dutyTypeNeeding(t, pria, "ANY", "any", 1)
	var parent, rivalUser string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, person_type) VALUES ($1, 'mum', 'A parent', 'active', 'guardian') RETURNING id::text`, s.tenantID).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'rtea', 'Rival teacher', 'active') RETURNING id::text`, s.dutyRival(t)).Scan(&rivalUser); err != nil {
		t.Fatal(err)
	}
	n := 0
	try := func(typ string, staff []string, extra string) int {
		n++
		return s.call("POST", "/duty-rosters", pria, rosterJSON(fmt.Sprintf("X%d", n), typ, "daily", "2026-06-01", staff, extra)).Code
	}
	for name, c := range map[string]struct {
		typ   string
		staff []string
		want  int
	}{
		"teaching duty, teaching and not-set staff":   {teach, []string{ann, cat}, 201},
		"teaching duty with a non-teaching person":    {teach, []string{ann, bob}, 400},
		"non-teaching duty, non-teaching and not-set": {non, []string{bob, cat}, 201},
		"non-teaching duty with a teaching person":    {non, []string{bob, ann}, 400},
		"any duty takes everyone":                     {anyone, []string{ann, bob, cat}, 201},
		"a parent's account":                          {anyone, []string{ann, parent}, 400},
		"another institute's user":                    {anyone, []string{rivalUser}, 400},
		"someone who is not a user":                   {anyone, []string{"00000000-0000-4000-8000-000000000000"}, 400},
		"the same person twice":                       {anyone, []string{ann, ann}, 400},
		"nobody on an active roster":                  {anyone, nil, 400},
	} {
		if got := try(c.typ, c.staff, ""); got != c.want {
			t.Errorf("%s = %d, want %d", name, got, c.want)
		}
	}
	if got := try(anyone, nil, `"status":"inactive"`); got != 201 {
		t.Errorf("an inactive roster without staff = %d, want 201", got)
	}
	many := make([]string, 51)
	for i := range many {
		many[i] = ann
	}
	if got := try(anyone, many, ""); got != 400 {
		t.Errorf("51 people = %d, want 400", got)
	}
	// the message says who does not fit and why, on the staff list
	r := s.call("POST", "/duty-rosters", pria, rosterJSON("MSG", teach, "daily", "2026-06-01", []string{bob}, ""))
	if r.Code != 400 || !strings.Contains(r.Body.String(), "staffUserIds") || !strings.Contains(r.Body.String(), "non-teaching") {
		t.Errorf("mismatch message = %d %s", r.Code, r.Body)
	}
	// changing the duty type re-checks the people; a person who has since left must be taken off the list
	roster := s.makeRoster(t, pria, rosterJSON("CH", anyone, "daily", "2026-06-01", []string{ann, bob}, ""))
	if r := s.call("PUT", "/duty-rosters/"+roster, pria, rosterJSON("CH", teach, "daily", "2026-06-01", []string{ann, bob}, "")); r.Code != 400 {
		t.Errorf("change to a duty type that does not fit = %d", r.Code)
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'disabled' WHERE id = $1`, bob); err != nil {
		t.Fatal(err)
	}
	if r := s.call("PUT", "/duty-rosters/"+roster, pria, rosterJSON("CH", anyone, "daily", "2026-06-01", []string{ann, bob}, "")); r.Code != 400 {
		t.Errorf("a person who has left on the list = %d, want 400", r.Code)
	}
	if r := s.call("PUT", "/duty-rosters/"+roster, pria, rosterJSON("CH", anyone, "daily", "2026-06-01", []string{ann}, "")); r.Code != 200 {
		t.Errorf("taking the person off = %d %s", r.Code, r.Body)
	}
	// the list shows the same order and names
	list := decode[struct {
		Items []struct {
			Code  string
			Staff []struct {
				Name     string
				Position int
			}
		}
	}](t, s.call("GET", "/duty-rosters?q=CH", pria, ""))
	if len(list.Items) != 1 || len(list.Items[0].Staff) != 1 || list.Items[0].Staff[0].Name != "ann" || list.Items[0].Staff[0].Position != 1 {
		t.Errorf("list = %+v", list)
	}
}

// TestRosterAssignmentsReachTheTeacherAndSkipPeopleWhoLeft: a teacher sees only their own generated assignments, and a
// person who has left is skipped without moving anyone else's turn.
func TestRosterAssignmentsReachTheTeacherAndSkipPeopleWhoLeft(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	tina := s.signIn(t, "tina").AccessToken
	ann, _ := s.dutyUser(t, "ann", "")
	bob, _ := s.dutyUser(t, "bob", "")
	typ := s.dutyTypeNeeding(t, pria, "ONE", "any", 1)
	roster := s.makeRoster(t, pria, rosterJSON("R1", typ, "daily", "2026-06-01", []string{s.dutyID(t, "tina"), ann, bob}, ""))
	// every third day from the first (index 0, 3, ... 30): 11 of the 31 days
	if n := s.dutyTotal(t, "/duty-assignments?rosterId="+roster, tina); n != 11 {
		t.Errorf("the teacher sees %d of her assignments, want 11", n)
	}
	if n := s.dutyTotal(t, "/duty-assignments?rosterId="+roster, pria); n != 31 {
		t.Errorf("the principal sees %d, want 31", n)
	}
	theirs := s.onDate(t, roster, "2026-06-02")[0] // index 1: ann
	if r := s.call("GET", "/duty-assignments/"+theirs.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher reads someone else's generated assignment = %d, want 404", r.Code)
	}
	mine := s.onDate(t, roster, "2026-06-01")[0]
	if r := s.call("GET", "/duty-assignments/"+mine.ID, tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher reads her own generated assignment = %d", r.Code)
	}
	if r := s.call("PUT", "/duty-assignments/"+mine.ID, tina, `{"dutyDate":"2026-06-01","dutyTypeId":"`+typ+`","staffUserId":"`+s.dutyID(t, "tina")+`"}`); r.Code != http.StatusForbidden {
		t.Errorf("teacher edits her own = %d, want 403", r.Code)
	}

	// ann leaves: 2 July (her turn, index 31) and 5 July (index 34) stay empty; 3 July is bob's, 4 July is tina's
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'disabled' WHERE id = $1`, ann); err != nil {
		t.Fatal(err)
	}
	if _, err := dutyrosters.TopUpAll(bg, s.pool, dutyClockNow.AddDate(0, 0, 4)); err != nil {
		t.Fatal(err)
	}
	var late []genRow
	for _, r := range s.generated(t, roster) {
		if r.Date > "2026-07-01" {
			late = append(late, r)
		}
	}
	if got := plan(late); got != "07-03 bob, 07-04 tina" {
		t.Errorf("after ann left: %s", got)
	}
}
