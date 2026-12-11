package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type myDiaryWeek struct {
	WeekOf string
	Days   []struct {
		Date    string
		Entries []struct {
			ID, Homework string
			Period       *int
			SubjectName  *string
			TeacherName  *string
		}
	}
}

// TestFamilyDiaryShowsTheChildsSectionWeek: GET /me/diary gives the Monday-to-Sunday week containing weekOf of the
// diary of the child's class section (whole-day entries first, then by period), never another section's entries or a
// day outside the week. A parent reads only a linked child and a student only themselves (404 otherwise); a role
// without slf.timetable_and.view is refused (403). The read is audited.
func TestFamilyDiaryShowsTheChildsSectionWeek(t *testing.T) {
	s := newAccessStack(t)
	boss, nobody, tina := s.signIn(t, "boss").AccessToken, s.signIn(t, "nobody").AccessToken, s.signIn(t, "tina").AccessToken
	if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'slf') ON CONFLICT DO NOTHING`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = true WHERE tenant_id = $1 AND module_code = 'slf'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	x := newDiarySetup(t, s, boss)
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	enrol := func(code, name, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, x.year, x.class, sec))
		return kid
	}
	asha, meera := enrol("R-1", "Asha", x.secA), enrol("R-2", "Meera", x.secB)
	hash, _ := identity.HashPassword(password)
	account := func(name, personType, personID, role string) (string, string) {
		t.Helper()
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id)
			VALUES ($1, $2::text, $2::text, 'active', $3, $4, $5) RETURNING id::text`, s.tenantID, name, hash, personType, personID).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
			t.Fatal(err)
		}
		return uid, s.signIn(t, name).AccessToken
	}
	parentOf := func(name, kid string) (string, string) {
		g := mk("/guardians", fmt.Sprintf(`{"name":%q,"phone":"9876543210"}`, name))
		mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, kid, g))
		return account(name, "guardian", g, "parent")
	}
	mumID, mum := parentOf("ashamum", asha)
	_, dad := parentOf("meeradad", meera)
	_, meeraSelf := account("meera", "student", meera, "student")

	// this week in India: Monday .. Sunday; entries on both edges, just outside them, and in the other section
	ist, _ := time.LoadLocation("Asia/Kolkata")
	now := time.Now().In(ist)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	day := func(n int) string { return monday.AddDate(0, 0, n).Format("2006-01-02") }
	entry := func(mapping, date, extra string) string {
		return mk("/daily-diary-entries", diaryBody(mapping, date, extra))
	}
	mondayP2 := entry(x.mapA, day(0), fmt.Sprintf(`,"period":2,"subjectId":%q`, x.subject))
	mondayAll := entry(x.mapA, day(0), "")
	sunday := entry(x.mapA, day(6), "")
	entry(x.mapA, day(-1), "") // the Sunday before
	entry(x.mapA, day(7), "")  // the Monday after
	otherSection := entry(x.mapB, day(2), "")

	get := func(tok, student, weekOf string) *myDiaryWeekResult {
		t.Helper()
		path := "/me/diary?studentId=" + student
		if weekOf != "" {
			path += "&weekOf=" + weekOf
		}
		r := s.call("GET", path, tok, "")
		res := &myDiaryWeekResult{code: r.Code}
		if r.Code == http.StatusOK {
			res.week = decode[myDiaryWeek](t, r)
		}
		return res
	}
	for _, weekOf := range []string{day(0), day(3), day(6), ""} {
		res := get(mum, asha, weekOf)
		if res.code != http.StatusOK {
			t.Fatalf("parent weekOf=%q = %d", weekOf, res.code)
		}
		w := res.week
		if w.WeekOf != day(0) || len(w.Days) != 7 || w.Days[0].Date != day(0) || w.Days[6].Date != day(6) {
			t.Fatalf("weekOf=%q: week %s with %d days, want %s and 7", weekOf, w.WeekOf, len(w.Days), day(0))
		}
		var got []string
		for _, d := range w.Days {
			for _, e := range d.Entries {
				got = append(got, d.Date+":"+e.ID)
			}
		}
		want := []string{day(0) + ":" + mondayAll, day(0) + ":" + mondayP2, day(6) + ":" + sunday}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("weekOf=%q entries = %v, want %v", weekOf, got, want)
		}
		if e := w.Days[0].Entries[1]; e.SubjectName == nil || *e.SubjectName != "Mathematics" || e.TeacherName == nil || *e.TeacherName != "boss" {
			t.Errorf("entry = %+v", e)
		}
	}
	if res := get(mum, asha, day(7)); res.code != http.StatusOK || res.week.WeekOf != day(7) || len(res.week.Days[0].Entries) != 1 {
		t.Errorf("next week = %d %+v", res.code, res.week)
	}
	if res := get(meeraSelf, meera, day(2)); res.code != http.StatusOK || len(res.week.Days[2].Entries) != 1 || res.week.Days[2].Entries[0].ID != otherSection {
		t.Errorf("student's own week = %d %+v", res.code, res.week)
	}

	// another family's child, or another student, is not found; no permission is refused
	for name, c := range map[string]struct{ tok, kid string }{"parent other child": {mum, meera}, "other parent": {dad, asha}, "student other": {meeraSelf, asha}} {
		if res := get(c.tok, c.kid, day(0)); res.code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, res.code)
		}
	}
	for name, tok := range map[string]string{"no role": nobody, "teacher": tina} {
		if res := get(tok, asha, day(0)); res.code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", name, res.code)
		}
	}
	if res := get(mum, asha, "2026-02-30"); res.code != http.StatusBadRequest {
		t.Errorf("bad weekOf = %d, want 400", res.code)
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'slf.diary.read' AND actor_id = $1::uuid AND resource_id = $2`, mumID, asha).Scan(&n); err != nil || n < 5 {
		t.Errorf("audited reads = %d (%v), want at least 5", n, err)
	}
}

type myDiaryWeekResult struct {
	code int
	week myDiaryWeek
}
