package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type bellBody struct {
	ID, Name, Status, EffectiveFrom string
	DivisionID, DivisionName        *string
	Weekdays                        []int
	Slots                           []struct {
		Position, PeriodNo int
		Kind, StartTime    string
	}
}

func bellJSON(div, name, days, from, to, status string) string {
	d, t, st := "null", "null", ""
	if div != "" {
		d = fmt.Sprintf("%q", div)
	}
	if to != "" {
		t = fmt.Sprintf("%q", to)
	}
	if status != "" {
		st = fmt.Sprintf(`"status":%q,`, status)
	}
	return fmt.Sprintf(`{"divisionId":%s,"name":%q,"weekdays":%s,"effectiveFrom":%q,"effectiveTo":%s,%s"slots":[
		{"kind":"period","periodNo":1,"startTime":"08:00","endTime":"08:40"},
		{"kind":"short_break","label":"Break","startTime":"08:40","endTime":"08:50"},
		{"kind":"period","periodNo":2,"startTime":"08:50","endTime":"09:30"}]}`, d, name, days, from, t, st)
}

// TestBellSchedulesFollowThePermissionMatrix: the Admin and the Principal manage bell schedules (aca.timetable_planner.*);
// the Registrar, the HR manager and a Teacher (whose class-section grant reads school masters school-wide) only read;
// the Accountant and a user with no role are refused everything; anonymous callers get 401; another institute's
// schedules are invisible and untouchable; with the Academics module off every route is 404; changes are audited.
func TestBellSchedulesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	boss, pria := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken
	_, hr := s.dutyUser(t, "hrm", "hr_manager")
	clerk, tina, acct, nobody := s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken

	rec := s.call("POST", "/timetable-bell-schedules", pria, bellJSON("", "Regular", "[5,1,2,3,4]", "2026-04-01", "", ""))
	if rec.Code != http.StatusCreated {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	one := decode[bellBody](t, rec)
	if one.Status != "active" || one.DivisionID != nil || len(one.Weekdays) != 5 || one.Weekdays[0] != 1 || len(one.Slots) != 3 || one.Slots[2].Position != 3 || one.Slots[2].PeriodNo != 2 {
		t.Errorf("created = %+v", one)
	}
	path := "/timetable-bell-schedules/" + one.ID
	body := bellJSON("", "Regular", "[1,2,3,4,5]", "2026-04-01", "", "")
	writes := [][3]string{{"POST", "/timetable-bell-schedules", body}, {"PUT", path, body}, {"DELETE", path, ""}}
	for name, tok := range map[string]string{"registrar": clerk, "teacher": tina, "hr manager": hr} {
		for _, p := range []string{"/timetable-bell-schedules", path} {
			if r := s.call("GET", p, tok, ""); r.Code != http.StatusOK {
				t.Errorf("%s GET %s = %d", name, p, r.Code)
			}
		}
		for _, o := range writes {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		for _, o := range append([][3]string{{"GET", "/timetable-bell-schedules", ""}, {"GET", path, ""}}, writes...) {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, o := range append([][3]string{{"GET", "/timetable-bell-schedules", ""}, {"GET", path, ""}}, writes...) {
		if r := s.call(o[0], o[1], "", o[2]); r.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s = %d, want 401", o[0], o[1], r.Code)
		}
	}
	if r := s.call("PUT", path, boss, bellJSON("", "Regular long", "[1,2,3,4,5]", "2026-04-01", "", "")); r.Code != http.StatusOK {
		t.Errorf("admin update = %d %s", r.Code, r.Body)
	}

	// another institute's schedule is not found, and does not appear in the list
	rival := s.dutyRival(t)
	var otherID string
	if err := s.adm.QueryRow(bg, `INSERT INTO timetable_bell_schedules (tenant_id, name, weekdays, effective_from) VALUES ($1, 'Rival', '{1}', '2026-04-01') RETURNING id::text`, rival).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	s.dutyNotFoundElsewhere(t, "/timetable-bell-schedules/"+otherID, boss, body)
	if n := s.dutyTotal(t, "/timetable-bell-schedules", boss); n != 1 {
		t.Errorf("list shows %d schedules, want only this institute's 1", n)
	}
	// a division of another institute cannot be named
	var rivalDiv string
	if err := s.adm.QueryRow(bg, `INSERT INTO school_divisions (tenant_id, code, name) VALUES ($1, 'S', 'Senior') RETURNING id::text`, rival).Scan(&rivalDiv); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/timetable-bell-schedules", boss, bellJSON(rivalDiv, "Sneaky", "[1]", "2026-04-01", "", "")); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "divisionId") {
		t.Errorf("foreign division = %d %s, want 400 on divisionId", r.Code, r.Body)
	}

	// audit: create, update (before and after), and later delete each leave a row
	if r := s.call("DELETE", path, pria, ""); r.Code != http.StatusNoContent {
		t.Fatalf("principal delete = %d", r.Code)
	}
	if n := s.dutyAudit(t, "timetable_bell_schedule"); n != 3 {
		t.Errorf("audit rows = %d, want 3 (create, update, delete)", n)
	}
	var before, after *string
	if err := s.adm.QueryRow(bg, `SELECT before::text, after::text FROM audit_log WHERE tenant_id = $1 AND action = 'timetable_bell_schedules.update'`, s.tenantID).Scan(&before, &after); err != nil || before == nil || after == nil ||
		!strings.Contains(*before, `"Regular"`) || !strings.Contains(*after, `"Regular long"`) {
		t.Errorf("update audit before/after = %v / %v (%v)", before, after, err)
	}
	if r := s.call("GET", path, boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted GET = %d, want 404", r.Code)
	}

	// module off
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'aca'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][3]string{{"GET", "/timetable-bell-schedules", ""}, {"POST", "/timetable-bell-schedules", body}} {
		if r := s.call(o[0], o[1], boss, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("%s with the module off = %d, want 404 even for the admin", o[0], r.Code)
		}
	}
}

// TestBellScheduleConflictRules: a division has one active schedule in force for a weekday on any date (409
// schedule_overlap). A split by weekday (half-day Saturday), by date (summer and winter), by division, an inactive
// schedule, and a schedule against itself on update are all fine. Names are unique per division.
func TestBellScheduleConflictRules(t *testing.T) {
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	div := decode[idBody](t, s.call("POST", "/school-divisions", boss, `{"code":"SEN","name":"Senior"}`)).ID
	mk := func(body string, want int) string {
		t.Helper()
		r := s.call("POST", "/timetable-bell-schedules", boss, body)
		if r.Code != want {
			t.Fatalf("create %.80s = %d %s, want %d", body, r.Code, r.Body, want)
		}
		if want != http.StatusCreated {
			if want == http.StatusConflict && !strings.Contains(r.Body.String(), "schedule_overlap") {
				t.Errorf("409 body = %s", r.Body)
			}
			return ""
		}
		return decode[bellBody](t, r).ID
	}
	weekdays := mk(bellJSON("", "Mon to Fri", "[1,2,3,4,5]", "2026-04-01", "2026-09-30", ""), http.StatusCreated)
	mk(bellJSON("", "Saturday", "[6]", "2026-04-01", "", ""), http.StatusCreated)                         // other weekday
	mk(bellJSON("", "Winter", "[1,2,3,4,5]", "2026-10-01", "", ""), http.StatusCreated)                   // other dates
	mk(bellJSON(div, "Senior regular", "[1,2,3,4,5]", "2026-04-01", "", ""), http.StatusCreated)          // other division
	mk(bellJSON("", "Dormant", "[1,2,3,4,5]", "2026-04-01", "", "inactive"), http.StatusCreated)          // inactive: not in force
	mk(bellJSON("", "Clash by day", "[5,6]", "2026-06-01", "2026-06-30", ""), http.StatusConflict)        // Friday inside Mon-Fri
	mk(bellJSON("", "Clash on the last day", "[2]", "2026-09-30", "2026-09-30", ""), http.StatusConflict) // one day, the last day of the first range (end date is inclusive)
	mk(bellJSON(div, "Senior clash", "[3]", "2027-01-01", "", ""), http.StatusConflict)                   // inside the division's open range
	mk(bellJSON("", "mon to fri", "[7]", "2026-04-01", "", ""), http.StatusBadRequest)                    // name taken, any case
	if r := s.call("PUT", "/timetable-bell-schedules/"+weekdays, boss, bellJSON("", "Mon to Fri", "[1,2,3,4]", "2026-04-01", "2026-12-31", "")); r.Code != http.StatusConflict {
		t.Errorf("stretching into the winter schedule = %d, want 409", r.Code)
	}
	if r := s.call("PUT", "/timetable-bell-schedules/"+weekdays, boss, bellJSON("", "Mon to Fri", "[1,2,3,4,5]", "2026-04-01", "2026-09-30", "")); r.Code != http.StatusOK {
		t.Errorf("saving a schedule against itself = %d %s, want 200", r.Code, r.Body)
	}
	// reactivating the dormant schedule would clash
	var dormant string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM timetable_bell_schedules WHERE tenant_id = $1 AND name = 'Dormant'`, s.tenantID).Scan(&dormant); err != nil {
		t.Fatal(err)
	}
	if r := s.call("PUT", "/timetable-bell-schedules/"+dormant, boss, bellJSON("", "Dormant", "[1,2,3,4,5]", "2026-04-01", "", "active")); r.Code != http.StatusConflict {
		t.Errorf("activating a clashing schedule = %d, want 409", r.Code)
	}
	// deleting frees the days
	if r := s.call("DELETE", "/timetable-bell-schedules/"+weekdays, boss, ""); r.Code != http.StatusNoContent {
		t.Fatal(r.Code)
	}
	mk(bellJSON("", "Clash by day", "[5]", "2026-06-01", "2026-06-30", ""), http.StatusCreated)
	// filters
	if n := s.dutyTotal(t, "/timetable-bell-schedules?divisionId=default", boss); n != 4 {
		t.Errorf("default-division schedules = %d, want 4", n)
	}
	if n := s.dutyTotal(t, "/timetable-bell-schedules?divisionId="+div, boss); n != 1 {
		t.Errorf("division schedules = %d, want 1", n)
	}
	if n := s.dutyTotal(t, "/timetable-bell-schedules?status=inactive", boss); n != 1 {
		t.Errorf("inactive schedules = %d, want 1", n)
	}
	// slot problems come back keyed by index
	bad := strings.Replace(bellJSON("", "Bad", "[1]", "2026-04-01", "", ""), `"startTime":"08:50"`, `"startTime":"08:45"`, 1)
	if r := s.call("POST", "/timetable-bell-schedules", boss, bad); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "slots[2].startTime") {
		t.Errorf("overlapping slots = %d %s", r.Code, r.Body)
	}
}
