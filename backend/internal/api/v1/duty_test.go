package apiv1_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// dutyUser adds a user holding one of the institute's default roles (by template code) and signs them in. It returns
// the user's id and token.
func (s accessStack) dutyUser(t *testing.T, name, role string) (string, string) {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, name, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if role != "" {
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
			t.Fatal(err)
		}
	}
	return uid, s.signIn(t, name).AccessToken
}

// dutyMatrix checks the default access to one duty resource: the Admin and the Principal manage it; the Registrar, a
// Teacher (whose class-section grant reads these school masters school-wide, as with rooms) and the HR manager read
// but every write is refused; the Accountant and a user with no role are refused everything; anonymous callers get
// 401. The screen is offered to exactly the people who may read. ownOnly: the teacher reads only records naming them,
// so the teacher's GET of one (someone else's) is 404, checked by the caller's own test.
func (s accessStack) dutyMatrix(t *testing.T, list, one, body, screen string, ownOnly bool) {
	t.Helper()
	_, hr := s.dutyUser(t, "hrm", "hr_manager")
	clerk, tina, acct, nobody := s.signIn(t, "clerk").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	writes := [][3]string{{"POST", list, body}, {"PUT", one, body}, {"DELETE", one, ""}}
	for name, tok := range map[string]string{"registrar": clerk, "teacher": tina, "hr manager": hr} {
		for _, p := range []string{list, one} {
			if ownOnly && name == "teacher" && p == one {
				continue
			}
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
		for _, o := range append([][3]string{{"GET", list, ""}, {"GET", one, ""}}, writes...) {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	for _, o := range append([][3]string{{"GET", list, ""}, {"GET", one, ""}}, writes...) {
		if r := s.call(o[0], o[1], "", o[2]); r.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s = %d, want 401", o[0], o[1], r.Code)
		}
	}
	for user, want := range map[string]bool{"boss": true, "pria": true, "clerk": true, "tina": true, "hrm": true, "acct": false, "nobody": false} {
		got, _ := s.access(t, user)
		seen := false
		for _, n := range got.Workspace.Navigation {
			seen = seen || n.ScreenID == screen
		}
		if seen != want {
			t.Errorf("%s offered screen %s = %v, want %v", user, screen, seen, want)
		}
	}
}

// dutyTotal returns the total of a list the caller may read.
func (s accessStack) dutyTotal(t *testing.T, path, tok string) int {
	t.Helper()
	r := s.call("GET", path, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, r.Code, r.Body)
	}
	return decode[struct{ Page struct{ Total int } }](t, r).Page.Total
}

// dutyRival adds a second institute for cross-tenant checks.
func (s accessStack) dutyRival(t *testing.T) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// dutyAudit counts audit rows of one resource type in the demo institute.
func (s accessStack) dutyAudit(t *testing.T, resourceType string) int {
	t.Helper()
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND resource_type = $2`, s.tenantID, resourceType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// dutyNotFoundElsewhere checks that another institute's record cannot be read, changed or deleted.
func (s accessStack) dutyNotFoundElsewhere(t *testing.T, one, tok, body string) {
	t.Helper()
	for _, o := range [][3]string{{"GET", one, ""}, {"PUT", one, body}, {"DELETE", one, ""}} {
		if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s %s = %d, want 404", o[0], o[1], r.Code)
		}
	}
}

// TestDutyTypesFollowThePermissionMatrix: the Principal manages duty types (ACA-25); see dutyMatrix for everyone else.
// Codes are unique in any case and reusable after a delete, times come in pairs with the end after the start, another
// institute's types are invisible, and every change is audited.
func TestDutyTypesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	body := `{"code":"GATE","name":"Gate duty","staffType":"any","startTime":"07:30","endTime":"08:15","staffNeeded":2,"needsFreePeriod":true}`
	rec := s.call("POST", "/duty-types", pria, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Status, StartTime string
		StaffNeeded           int
		NeedsFreePeriod       bool
	}](t, rec)
	if got.Status != "active" || got.StartTime != "07:30" || got.StaffNeeded != 2 || !got.NeedsFreePeriod {
		t.Errorf("created = %+v", got)
	}
	one := "/duty-types/" + got.ID
	s.dutyMatrix(t, "/duty-types", one, body, "duty_types", false)

	for name, b := range map[string]string{
		"code taken (any case)": `{"code":"gate","name":"Again","staffType":"any","staffNeeded":1}`,
		"start without end":     `{"code":"D2","name":"x","staffType":"any","staffNeeded":1,"startTime":"08:00"}`,
		"end before start":      `{"code":"D3","name":"x","staffType":"any","staffNeeded":1,"startTime":"09:00","endTime":"08:00"}`,
		"no staff needed":       `{"code":"D4","name":"x","staffType":"any","staffNeeded":0}`,
		"unknown staff type":    `{"code":"D5","name":"x","staffType":"everyone","staffNeeded":1}`,
	} {
		if r := s.call("POST", "/duty-types", pria, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	rival := s.dutyRival(t)
	var rivalType string
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_types (tenant_id, code, name, staff_type) VALUES ($1, 'GATE2', 'Rival gate', 'any') RETURNING id::text`, rival).Scan(&rivalType); err != nil {
		t.Fatal(err)
	}
	s.dutyNotFoundElsewhere(t, "/duty-types/"+rivalType, pria, body)
	if n := s.dutyTotal(t, "/duty-types?staffType=any", pria); n != 1 {
		t.Errorf("duty types for anyone = %d, want 1 (own institute only)", n)
	}
	if r := s.call("PUT", one, pria, `{"code":"GATE","name":"Gate duty","staffType":"non_teaching","staffNeeded":1,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("edit = %d %s", r.Code, r.Body)
	}
	if n := s.dutyTotal(t, "/duty-types?status=inactive&staffType=non_teaching", pria); n != 1 {
		t.Errorf("inactive non-teaching types = %d, want 1", n)
	}
	if r := s.call("DELETE", one, s.signIn(t, "boss").AccessToken, ""); r.Code != http.StatusNoContent {
		t.Errorf("admin delete = %d", r.Code)
	}
	if r := s.call("GET", one, pria, ""); r.Code != http.StatusNotFound {
		t.Errorf("GET deleted = %d", r.Code)
	}
	if r := s.call("POST", "/duty-types", pria, body); r.Code != http.StatusCreated {
		t.Errorf("reuse a deleted type's code = %d %s", r.Code, r.Body)
	}
	if n := s.dutyAudit(t, "duty_type"); n < 4 {
		t.Errorf("audit rows = %d, want at least 4", n)
	}
}

// dutyType adds an active duty type through the API and returns its id.
func (s accessStack) dutyType(t *testing.T, tok, code string) string {
	t.Helper()
	r := s.call("POST", "/duty-types", tok, `{"code":"`+code+`","name":"Duty `+code+`","staffType":"any","staffNeeded":1}`)
	if r.Code != http.StatusCreated {
		t.Fatalf("add duty type %s = %d %s", code, r.Code, r.Body)
	}
	return decode[struct{ ID string }](t, r).ID
}

// TestDutyRostersFollowThePermissionMatrix: the Principal manages duty rosters (ACA-09); see dutyMatrix for everyone
// else. A weekly roster needs a weekday and a monthly one a day of the month, the dates and times must be in order, the
// duty type must be this institute's and active, and a type a roster uses cannot be deleted.
func TestDutyRostersFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	gate := s.dutyType(t, pria, "GATE")
	pid := s.dutyID(t, "pria")
	body := `{"code":"R1","title":"Monday gate","dutyTypeId":"` + gate + `","repeats":"weekly","weekday":"monday","dayOfMonth":5,"fromDate":"2026-06-01","staffUserIds":["` + pid + `"],"untilDate":"2027-03-31","startTime":"07:30","endTime":"08:15"}`
	rec := s.call("POST", "/duty-rosters", pria, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Status, DutyTypeName, Weekday string
		DayOfMonth                        *int
		IncludeClosedDays                 bool
	}](t, rec)
	if got.Status != "active" || got.DutyTypeName != "Duty GATE" || got.Weekday != "monday" || got.DayOfMonth != nil || got.IncludeClosedDays {
		t.Errorf("created = %+v (a weekly roster keeps no day of the month)", got)
	}
	one := "/duty-rosters/" + got.ID
	s.dutyMatrix(t, "/duty-rosters", one, body, "duty_rosters", false)

	rival := s.dutyRival(t)
	var rivalType, rivalRoster string
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_types (tenant_id, code, name, staff_type) VALUES ($1, 'RT', 'Rival type', 'any') RETURNING id::text`, rival).Scan(&rivalType); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_rosters (tenant_id, code, title, duty_type_id, repeats, from_date) VALUES ($1, 'RR', 'Rival roster', $2, 'daily', '2026-06-01') RETURNING id::text`, rival, rivalType).Scan(&rivalRoster); err != nil {
		t.Fatal(err)
	}
	inactive := s.dutyType(t, pria, "OLD")
	if r := s.call("PUT", "/duty-types/"+inactive, pria, `{"code":"OLD","name":"Old","staffType":"any","staffNeeded":1,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Fatalf("make type inactive = %d", r.Code)
	}
	for name, b := range map[string]string{
		"code taken (any case)":  `{"code":"r1","title":"x","dutyTypeId":"` + gate + `","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["` + pid + `"]}`,
		"weekly without weekday": `{"code":"R2","title":"x","dutyTypeId":"` + gate + `","repeats":"weekly","fromDate":"2026-06-01","staffUserIds":["` + pid + `"]}`,
		"monthly without day":    `{"code":"R3","title":"x","dutyTypeId":"` + gate + `","repeats":"monthly","weekday":"monday","fromDate":"2026-06-01","staffUserIds":["` + pid + `"]}`,
		"monthly day 32":         `{"code":"R4","title":"x","dutyTypeId":"` + gate + `","repeats":"monthly","dayOfMonth":32,"fromDate":"2026-06-01","staffUserIds":["` + pid + `"]}`,
		"until before from":      `{"code":"R5","title":"x","dutyTypeId":"` + gate + `","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["` + pid + `"],"untilDate":"2026-05-31"}`,
		"ends before starts":     `{"code":"R6","title":"x","dutyTypeId":"` + gate + `","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["` + pid + `"],"startTime":"09:00","endTime":"08:00"}`,
		"only a start time":      `{"code":"R7","title":"x","dutyTypeId":"` + gate + `","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["` + pid + `"],"startTime":"09:00"}`,
		"another school's type":  `{"code":"R8","title":"x","dutyTypeId":"` + rivalType + `","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["` + pid + `"]}`,
		"an inactive duty type":  `{"code":"R9","title":"x","dutyTypeId":"` + inactive + `","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["` + pid + `"]}`,
	} {
		if r := s.call("POST", "/duty-rosters", pria, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	s.dutyNotFoundElsewhere(t, "/duty-rosters/"+rivalRoster, pria, body)
	monthly := `{"code":"R10","title":"Fee day","dutyTypeId":"` + gate + `","repeats":"monthly","dayOfMonth":10,"fromDate":"2026-06-01","staffUserIds":["` + pid + `"],"includeClosedDays":true}`
	if r := s.call("POST", "/duty-rosters", pria, monthly); r.Code != http.StatusCreated {
		t.Errorf("monthly roster = %d %s", r.Code, r.Body)
	}
	if n := s.dutyTotal(t, "/duty-rosters?dutyTypeId="+gate+"&repeats=weekly", pria); n != 1 {
		t.Errorf("weekly gate rosters = %d, want 1", n)
	}
	if n := s.dutyTotal(t, "/duty-rosters", pria); n != 2 {
		t.Errorf("rosters = %d, want 2 (own institute only)", n)
	}
	// a type in use cannot be deleted; once its rosters are gone it can
	if r := s.call("DELETE", "/duty-types/"+gate, pria, ""); r.Code != http.StatusConflict {
		t.Errorf("delete a duty type in use = %d, want 409", r.Code)
	}
	// the roster keeps its type after the type is made inactive, so its other fields can still be edited
	if r := s.call("PUT", "/duty-types/"+gate, pria, `{"code":"GATE","name":"Duty GATE","staffType":"any","staffNeeded":1,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Fatalf("make gate inactive = %d", r.Code)
	}
	if r := s.call("PUT", one, pria, `{"code":"R1","title":"Daily gate","dutyTypeId":"`+gate+`","repeats":"daily","weekday":"monday","fromDate":"2026-06-01","staffUserIds":["`+pid+`"],"status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("edit a roster of an inactive type = %d %s", r.Code, r.Body)
	} else if g := decode[struct{ Weekday *string }](t, s.call("GET", one, pria, "")); g.Weekday != nil {
		t.Errorf("a daily roster kept weekday %q", *g.Weekday)
	}
	for _, r := range decode[struct{ Items []struct{ ID string } }](t, s.call("GET", "/duty-rosters", pria, "")).Items {
		if c := s.call("DELETE", "/duty-rosters/"+r.ID, pria, ""); c.Code != http.StatusNoContent {
			t.Errorf("delete roster = %d", c.Code)
		}
	}
	if r := s.call("DELETE", "/duty-types/"+gate, pria, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete a duty type no longer used = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/duty-rosters", pria, `{"code":"r1","title":"Again","dutyTypeId":"`+s.dutyType(t, pria, "LUNCH")+`","repeats":"daily","fromDate":"2026-06-01","staffUserIds":["`+pid+`"]}`); r.Code != http.StatusCreated {
		t.Errorf("reuse a deleted roster's code = %d %s", r.Code, r.Body)
	}
	if n := s.dutyAudit(t, "duty_roster"); n < 5 {
		t.Errorf("audit rows = %d, want at least 5", n)
	}
}

// TestDutyAssignmentsFollowThePermissionMatrix: the Principal manages duty assignments (ACA-19); see dutyMatrix for
// everyone else. The person on duty must be an active staff user of this institute (never a parent or another
// school's user), the duty type must be usable, the entity names the person and the duty, the list filters by dates,
// type and person, and a duty type with assignments cannot be deleted.
func TestDutyAssignmentsFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	gate, lunch := s.dutyType(t, pria, "GATE"), s.dutyType(t, pria, "LUNCH")
	tinaID, _ := s.dutyUser(t, "tina2", "teacher")
	leftID, _ := s.dutyUser(t, "left", "teacher")
	body := `{"dutyDate":"2026-06-01","dutyTypeId":"` + gate + `","staffUserId":"` + tinaID + `","startTime":"07:30","endTime":"08:15","remarks":"Main gate"}`
	rec := s.call("POST", "/duty-assignments", pria, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("principal create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct{ ID, Status, StaffName, DutyTypeName, DutyDate string }](t, rec)
	if got.Status != "scheduled" || got.StaffName != "tina2" || got.DutyTypeName != "Duty GATE" || got.DutyDate != "2026-06-01" {
		t.Errorf("created = %+v", got)
	}
	one := "/duty-assignments/" + got.ID
	s.dutyMatrix(t, "/duty-assignments", one, body, "duty_assignments", true)

	rival := s.dutyRival(t)
	var rivalUser, rivalType, rivalAssignment, parent string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'ruser', 'Rival teacher', 'active') RETURNING id::text`, rival).Scan(&rivalUser); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_types (tenant_id, code, name, staff_type) VALUES ($1, 'RT', 'Rival type', 'any') RETURNING id::text`, rival).Scan(&rivalType); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO duty_assignments (tenant_id, duty_date, duty_type_id, staff_user_id) VALUES ($1, '2026-06-01', $2, $3) RETURNING id::text`, rival, rivalType, rivalUser).Scan(&rivalAssignment); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, person_type) VALUES ($1, 'mum', 'A parent', 'active', 'guardian') RETURNING id::text`, s.tenantID).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'disabled' WHERE id = $1`, leftID); err != nil {
		t.Fatal(err)
	}
	assign := func(date, typ, who string) string {
		return `{"dutyDate":"` + date + `","dutyTypeId":"` + typ + `","staffUserId":"` + who + `"}`
	}
	for name, b := range map[string]string{
		"a parent on duty":           assign("2026-06-02", gate, parent),
		"another school's user":      assign("2026-06-02", gate, rivalUser),
		"a disabled staff member":    assign("2026-06-02", gate, leftID),
		"another school's duty type": assign("2026-06-02", rivalType, tinaID),
		"ends before starts":         `{"dutyDate":"2026-06-02","dutyTypeId":"` + gate + `","staffUserId":"` + tinaID + `","startTime":"09:00","endTime":"08:00"}`,
		"only an end time":           `{"dutyDate":"2026-06-02","dutyTypeId":"` + gate + `","staffUserId":"` + tinaID + `","endTime":"08:00"}`,
		"an unknown status":          `{"dutyDate":"2026-06-02","dutyTypeId":"` + gate + `","staffUserId":"` + tinaID + `","status":"pending"}`,
	} {
		if r := s.call("POST", "/duty-assignments", pria, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	s.dutyNotFoundElsewhere(t, "/duty-assignments/"+rivalAssignment, pria, body)
	for _, b := range []string{assign("2026-06-05", lunch, tinaID), assign("2026-06-10", gate, s.dutyID(t, "pria"))} {
		if r := s.call("POST", "/duty-assignments", pria, b); r.Code != http.StatusCreated {
			t.Fatalf("add assignment = %d %s", r.Code, r.Body)
		}
	}
	for q, want := range map[string]int{
		"":                                       3,
		"?fromDate=2026-06-02":                   2,
		"?fromDate=2026-06-01&toDate=2026-06-05": 2,
		"?toDate=2026-06-01":                     1,
		"?dutyTypeId=" + gate:                    2,
		"?staffUserId=" + tinaID:                 2,
		"?staffUserId=" + tinaID + "&dutyTypeId=" + lunch: 1,
		"?q=main":      1,
		"?status=done": 0,
	} {
		if n := s.dutyTotal(t, "/duty-assignments"+q, pria); n != want {
			t.Errorf("assignments%s = %d, want %d", q, n, want)
		}
	}
	// a person who has left keeps their past assignments editable; only a newly named person must be active staff
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'disabled' WHERE id = $1`, tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("PUT", one, pria, `{"dutyDate":"2026-06-01","dutyTypeId":"`+gate+`","staffUserId":"`+tinaID+`","status":"done"}`); r.Code != http.StatusOK {
		t.Errorf("mark a past duty done = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/duty-types/"+lunch, pria, ""); r.Code != http.StatusConflict {
		t.Errorf("delete a duty type with assignments = %d, want 409", r.Code)
	}
	if r := s.call("DELETE", one, pria, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("GET", one, pria, ""); r.Code != http.StatusNotFound {
		t.Errorf("GET deleted = %d", r.Code)
	}
	// a teacher reads only their own assignments (founder, 2026-11-30): someone else's is not found, even by id
	tina := s.signIn(t, "tina").AccessToken
	if n := s.dutyTotal(t, "/duty-assignments", tina); n != 0 {
		t.Errorf("teacher with no duties sees %d", n)
	}
	rec = s.call("POST", "/duty-assignments", pria, assign("2026-06-11", gate, s.dutyID(t, "tina")))
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign the teacher = %d %s", rec.Code, rec.Body)
	}
	mine := decode[struct{ ID string }](t, rec).ID
	others := decode[struct {
		Items []struct{ ID string }
	}](t, s.call("GET", "/duty-assignments?staffUserId="+s.dutyID(t, "pria"), pria, "")).Items
	if len(others) != 1 {
		t.Fatalf("principal's own assignments = %d", len(others))
	}
	for q, want := range map[string]int{"": 1, "?staffUserId=" + s.dutyID(t, "pria"): 0, "?dutyTypeId=" + gate: 1} {
		if n := s.dutyTotal(t, "/duty-assignments"+q, tina); n != want {
			t.Errorf("teacher assignments%s = %d, want %d", q, n, want)
		}
	}
	if r := s.call("GET", "/duty-assignments/"+mine, tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher GET own = %d", r.Code)
	}
	if r := s.call("GET", "/duty-assignments/"+others[0].ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher GET someone else's = %d, want 404", r.Code)
	}
	if r := s.call("PUT", "/duty-assignments/"+mine, tina, assign("2026-06-11", gate, s.dutyID(t, "tina"))); r.Code != http.StatusForbidden {
		t.Errorf("teacher edits own = %d, want 403", r.Code)
	}
	_, hr := s.dutyUser(t, "hrm2", "hr_manager")
	if n := s.dutyTotal(t, "/duty-assignments", hr); n != 3 {
		t.Errorf("hr manager sees %d, want all 3", n)
	}
	if n := s.dutyAudit(t, "duty_assignment"); n < 5 {
		t.Errorf("audit rows = %d, want at least 5", n)
	}
}

// dutyID returns the id of a demo user.
func (s accessStack) dutyID(t *testing.T, username string) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = $2`, s.tenantID, username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// setStaffType sets users.staff_type directly (the users API has its own test).
func (s accessStack) setStaffType(t *testing.T, userID, staffType string) {
	t.Helper()
	var v any
	if staffType != "" {
		v = staffType
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET staff_type = $2 WHERE id = $1`, userID, v); err != nil {
		t.Fatal(err)
	}
}

// dutyTypeOf adds a duty type for the given staff type.
func (s accessStack) dutyTypeOf(t *testing.T, tok, code, staffType string) string {
	t.Helper()
	r := s.call("POST", "/duty-types", tok, `{"code":"`+code+`","name":"Duty `+code+`","staffType":"`+staffType+`","staffNeeded":1}`)
	if r.Code != http.StatusCreated {
		t.Fatalf("add duty type %s = %d %s", code, r.Code, r.Body)
	}
	return decode[struct{ ID string }](t, r).ID
}

// TestDutyAssignmentsMatchTheStaffType: a duty for teaching staff takes a teaching or not-yet-typed person, one for
// non-teaching staff a non-teaching or not-yet-typed person, "any" takes everyone (founder, 2026-11-30). The rule applies
// when the person or the duty type is newly set; an old assignment stays editable after the person's type changes.
func TestDutyAssignmentsMatchTheStaffType(t *testing.T) {
	s := newAccessStack(t)
	pria := s.signIn(t, "pria").AccessToken
	teach, non, anyone := s.dutyTypeOf(t, pria, "TEACH", "teaching"), s.dutyTypeOf(t, pria, "NON", "non_teaching"), s.dutyTypeOf(t, pria, "ANY", "any")
	ann, _ := s.dutyUser(t, "ann", "teacher")
	bob, _ := s.dutyUser(t, "bob", "teacher")
	cal, _ := s.dutyUser(t, "cal", "teacher")
	s.setStaffType(t, ann, "teaching")
	s.setStaffType(t, bob, "non_teaching") // cal stays not set
	assign := func(typ, who string) string {
		return `{"dutyDate":"2026-06-01","dutyTypeId":"` + typ + `","staffUserId":"` + who + `"}`
	}
	for _, c := range []struct {
		name, typ, who string
		want           int
	}{
		{"teaching duty, teaching person", teach, ann, 201}, {"teaching duty, not-set person", teach, cal, 201},
		{"teaching duty, non-teaching person", teach, bob, 400},
		{"non-teaching duty, non-teaching person", non, bob, 201}, {"non-teaching duty, not-set person", non, cal, 201},
		{"non-teaching duty, teaching person", non, ann, 400},
		{"any duty, teaching person", anyone, ann, 201}, {"any duty, non-teaching person", anyone, bob, 201},
	} {
		r := s.call("POST", "/duty-assignments", pria, assign(c.typ, c.who))
		if r.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.name, r.Code, r.Body, c.want)
		}
		if c.want == 400 && !strings.Contains(r.Body.String(), "staffUserId") {
			t.Errorf("%s: the error must name staffUserId: %s", c.name, r.Body)
		}
	}
	// an update that changes the person or the type is checked; one that changes neither is not
	rec := s.call("POST", "/duty-assignments", pria, assign(teach, ann))
	id := decode[struct{ ID string }](t, rec).ID
	one := "/duty-assignments/" + id
	if r := s.call("PUT", one, pria, assign(teach, bob)); r.Code != http.StatusBadRequest {
		t.Errorf("change the person to a mismatch = %d", r.Code)
	}
	if r := s.call("PUT", one, pria, assign(non, ann)); r.Code != http.StatusBadRequest {
		t.Errorf("change the type to a mismatch = %d", r.Code)
	}
	s.setStaffType(t, ann, "non_teaching") // the person's type changes after the assignment was made
	if r := s.call("PUT", one, pria, `{"dutyDate":"2026-06-01","dutyTypeId":"`+teach+`","staffUserId":"`+ann+`","status":"done"}`); r.Code != http.StatusOK {
		t.Errorf("edit an old assignment after the person's type changed = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", one, pria, assign(teach, cal)); r.Code != http.StatusOK {
		t.Errorf("change to a not-set person = %d %s", r.Code, r.Body)
	}
}
