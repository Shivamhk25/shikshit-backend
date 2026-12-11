package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// TestAcademicYearCalendarOverview: terms, holidays, events and exams of the year are merged in date order; the month
// and kind filters, paging and counts agree with the source rows; inactive and deleted rows are left out; unknown
// year, bad month and bad paging are 400; only holders of aca.academic_year_calendar.view may read; another school's
// rows never appear; with the module off the route answers 404.
func TestAcademicYearCalendarOverview(t *testing.T) {
	s := newAccessStack(t)
	hash, _ := identity.HashPassword(password)
	mkUser := func(name, scope string, perms ...string) string {
		t.Helper()
		var rid, uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, $2::text, $2::text) RETURNING id::text`, s.tenantID, name).Scan(&rid); err != nil {
			t.Fatal(err)
		}
		for _, p := range perms {
			if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, $3, $4)`, s.tenantID, rid, p, scope); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, name, hash).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
			t.Fatal(err)
		}
		return s.signIn(t, name).AccessToken
	}
	viewer := mkUser("cview", "tenant", "aca.academic_year_calendar.view")
	teacher := mkUser("cteach", "class_section", "aca.academic_year_calendar.view")
	editorOnly := mkUser("cedit", "tenant", "aca.holiday_calendars.view", "aca.academic_calendars.view")
	boss := s.signIn(t, "boss").AccessToken
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	year := mk("/academic-years", `{"code":"Y1","name":"2026-27","startDate":"2026-04-01","endDate":"2027-03-31"}`)
	mk("/academic-terms", fmt.Sprintf(`{"yearId":%q,"code":"T1","title":"Term 1","startDate":"2026-04-01","endDate":"2026-09-30"}`, year))
	mk("/holidays", fmt.Sprintf(`{"yearId":%q,"title":"Independence Day","holidayType":"public","startDate":"2026-08-15","endDate":"2026-08-15"}`, year))
	hidden := mk("/holidays", fmt.Sprintf(`{"yearId":%q,"title":"Retired holiday","holidayType":"school","startDate":"2026-08-20","endDate":"2026-08-20","status":"inactive"}`, year))
	deleted := mk("/calendar-events", fmt.Sprintf(`{"yearId":%q,"title":"Cancelled fair","eventType":"event","startDate":"2026-08-21","endDate":"2026-08-21"}`, year))
	mk("/calendar-events", fmt.Sprintf(`{"yearId":%q,"title":"Sports day","eventType":"activity","startDate":"2026-08-10","endDate":"2026-08-12"}`, year))
	mk("/calendar-events", fmt.Sprintf(`{"yearId":%q,"title":"Half-yearly exams","eventType":"exam","startDate":"2026-09-20","endDate":"2026-09-30","isExaminationDay":true}`, year))
	if r := s.call("DELETE", "/calendar-events/"+deleted, boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete event = %d", r.Code)
	}
	_ = hidden

	// another school with an entry in its own year that must never show
	var other, otherYear string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('cal-rival', 'Rival') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'Y1', 'Rival year', '2026-04-01', '2027-03-31') RETURNING id::text`, other).Scan(&otherYear); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO holidays (tenant_id, year_id, title, holiday_type, start_date, end_date) VALUES ($1, $2, 'Rival holiday', 'public', '2026-08-16', '2026-08-16')`, other, otherYear); err != nil {
		t.Fatal(err)
	}

	type entry struct{ Kind, Title, Subtype, StartDate string }
	type overview struct {
		YearName, From, To string
		Counts             struct{ Terms, Holidays, Events, Exams int }
		Items              []entry
		Page               struct{ Number, Size, Total int }
	}
	path := func(extra string) string { return "/academic-year-calendar/overview?yearId=" + year + extra }
	get := func(tok, p string) overview {
		t.Helper()
		r := s.call("GET", p, tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", p, r.Code, r.Body)
		}
		return decode[overview](t, r)
	}

	all := get(viewer, path(""))
	want := []string{"Term 1", "Sports day", "Independence Day", "Half-yearly exams"}
	if len(all.Items) != len(want) || all.Page.Total != 4 || all.YearName != "2026-27" || all.From != "2026-04-01" || all.To != "2027-03-31" {
		t.Fatalf("year = %+v", all)
	}
	for i, w := range want {
		if all.Items[i].Title != w {
			t.Errorf("item %d = %q, want %q (date order)", i, all.Items[i].Title, w)
		}
	}
	if all.Items[3].Kind != "exam" || all.Items[1].Kind != "event" || all.Items[2].Subtype != "public" || all.Items[0].Kind != "term" {
		t.Errorf("kinds = %+v", all.Items)
	}
	if c := all.Counts; c.Terms != 1 || c.Holidays != 1 || c.Events != 1 || c.Exams != 1 {
		t.Errorf("counts = %+v, want one of each (inactive and deleted left out)", c)
	}
	if got := get(teacher, path("")); got.Page.Total != 4 {
		t.Errorf("teacher with a narrow grant = %+v, want the whole calendar (it holds no child data)", got.Page)
	}

	aug := get(viewer, path("&month=2026-08"))
	if aug.From != "2026-08-01" || aug.To != "2026-08-31" || len(aug.Items) != 3 || aug.Counts.Exams != 0 || aug.Counts.Terms != 1 {
		t.Errorf("August = %+v, want term + sports day + holiday", aug)
	}
	if feb := get(viewer, path("&month=2027-02")); len(feb.Items) != 0 || feb.Page.Total != 0 {
		t.Errorf("February = %+v, want empty", feb)
	}
	if ex := get(viewer, path("&kind=exam")); len(ex.Items) != 1 || ex.Page.Total != 1 || ex.Counts.Terms != 1 {
		t.Errorf("kind=exam = %+v (counts stay for the window)", ex)
	}
	p2 := get(viewer, path("&pageSize=3&page=2"))
	if len(p2.Items) != 1 || p2.Items[0].Title != "Half-yearly exams" || p2.Page.Total != 4 {
		t.Errorf("page 2 = %+v", p2)
	}

	for name, p := range map[string]string{
		"unknown year":  "/academic-year-calendar/overview?yearId=00000000-0000-0000-0000-000000000001",
		"other school":  "/academic-year-calendar/overview?yearId=" + otherYear,
		"bad month":     path("&month=2026-13"),
		"month outside": path("&month=2030-01"),
		"bad kind":      path("&kind=party"),
		"page 0":        path("&page=0"),
		"huge page":     path("&pageSize=500"),
	} {
		if r := s.call("GET", p, viewer, ""); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, r.Code)
		}
	}
	for name, tok := range map[string]string{"other aca grants": editorOnly, "no role": s.signIn(t, "nobody").AccessToken} {
		if r := s.call("GET", path(""), tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("GET", path(""), "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d, want 401", r.Code)
	}
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'aca'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", path(""), boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("module off = %d, want 404", r.Code)
	}
}
