package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type diaryEntry struct {
	ID, ClassSectionID, ClassName, Date, Homework string
	SubjectName, TeacherName, HomeworkDue         *string
	Period                                        *int
}

type diaryPage struct{ Items []diaryEntry }

// diarySetup is a year around today (India), Class 5 with sections A and B, and a subject.
type diarySetup struct {
	year, class, secA, secB string
	mapA, mapB, subject     string
	d                       func(int) string
}

func newDiarySetup(t *testing.T, s accessStack, boss string) diarySetup {
	t.Helper()
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	ist, _ := time.LoadLocation("Asia/Kolkata")
	today := time.Now().In(ist)
	d := func(n int) string { return today.AddDate(0, 0, n).Format("2006-01-02") }
	year := mk("/academic-years", fmt.Sprintf(`{"code":"Y1","name":"This year","startDate":%q,"endDate":%q,"isCurrent":true}`, d(-300), d(60)))
	class := mk("/classes", `{"code":"V","name":"Class 5","displayOrder":5}`)
	secA := mk("/sections", `{"code":"A","name":"A"}`)
	secB := mk("/sections", `{"code":"B","name":"B"}`)
	return diarySetup{
		year: year, class: class, secA: secA, secB: secB,
		mapA:    mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secA)),
		mapB:    mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, year, class, secB)),
		subject: mk("/subjects", `{"code":"MATH","name":"Mathematics","category":"core","area":"mathematics","credits":4}`),
		d:       d,
	}
}

func diaryBody(mapping, date string, extra string) string {
	return fmt.Sprintf(`{"classSectionId":%q,"date":%q,"homework":"Exercise 4.2"%s}`, mapping, date, extra)
}

// TestDailyDiaryFollowsPermissionsScopeAndDayRule: the Admin and Principal write any class section; the Registrar only
// reads; the Accountant and a user with no role are refused. A teacher (the seeded Teacher role, migration 000108) reads
// and writes only the class sections assigned to them, and any other entry answers as if it did not exist. An entry is
// changed or deleted only on its own date (409 day_closed), and homework cannot be due before it is given.
func TestDailyDiaryFollowsPermissionsScopeAndDayRule(t *testing.T) {
	s := newAccessStack(t)
	boss, pria, clerk := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken
	acct, nobody, tina := s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken, s.signIn(t, "tina").AccessToken
	x := newDiarySetup(t, s, boss)
	d := x.d

	create := func(tok, body string, want int) diaryEntry {
		t.Helper()
		r := s.call("POST", "/daily-diary-entries", tok, body)
		if r.Code != want {
			t.Fatalf("create %s = %d %s, want %d", body, r.Code, r.Body, want)
		}
		if want != http.StatusCreated {
			return diaryEntry{}
		}
		return decode[diaryEntry](t, r)
	}

	// permission matrix
	if r := s.call("GET", "/daily-diary-entries", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		if r := s.call("GET", "/daily-diary-entries", tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s list = %d, want 403", name, r.Code)
		}
		create(tok, diaryBody(x.mapA, d(0), ""), http.StatusForbidden)
	}
	create(clerk, diaryBody(x.mapA, d(0), ""), http.StatusForbidden)
	bTodayB := create(boss, diaryBody(x.mapB, d(0), fmt.Sprintf(`,"subjectId":%q,"period":2,"homeworkDue":%q`, x.subject, d(2))), http.StatusCreated)
	if bTodayB.ClassName != "Class 5 B" || bTodayB.SubjectName == nil || *bTodayB.SubjectName != "Mathematics" ||
		bTodayB.TeacherName == nil || *bTodayB.TeacherName != "boss" || bTodayB.Period == nil || *bTodayB.Period != 2 {
		t.Errorf("created = %+v", bTodayB)
	}
	pTodayA := create(pria, diaryBody(x.mapA, d(0), ""), http.StatusCreated)
	bYesterdayA := create(boss, diaryBody(x.mapA, d(-1), ""), http.StatusCreated)
	if r := s.call("GET", "/daily-diary-entries", clerk, ""); r.Code != http.StatusOK || len(decode[diaryPage](t, r).Items) != 3 {
		t.Errorf("registrar list = %d %s, want all 3", r.Code, r.Body)
	}

	// field rules
	for name, body := range map[string]string{
		"before_date":  diaryBody(x.mapA, d(0), fmt.Sprintf(`,"homeworkDue":%q`, d(-1))),
		"outside_year": diaryBody(x.mapA, d(90), ""),
		"out_of_range": diaryBody(x.mapA, d(0), `,"period":13`),
	} {
		if r := s.call("POST", "/daily-diary-entries", boss, body); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, r.Code, r.Body)
		} else if name != "out_of_range" && !strings.Contains(r.Body.String(), name) {
			t.Errorf("%s body = %s", name, r.Body)
		}
	}

	// a teacher with no class section assigned sees nothing and may write nowhere
	if r := s.call("GET", "/daily-diary-entries", tina, ""); r.Code != http.StatusOK || len(decode[diaryPage](t, r).Items) != 0 {
		t.Errorf("unassigned teacher list = %d %s, want empty", r.Code, r.Body)
	}
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}

	// the teacher's own section: list, read, write
	r := s.call("GET", "/daily-diary-entries?sort=date", tina, "")
	if got := decode[diaryPage](t, r); r.Code != http.StatusOK || len(got.Items) != 2 || got.Items[0].ID != bYesterdayA.ID || got.Items[1].ID != pTodayA.ID {
		t.Errorf("teacher list = %d %s, want section A's two entries", r.Code, r.Body)
	}
	if r := s.call("GET", "/daily-diary-entries/"+pTodayA.ID, tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher own GET = %d", r.Code)
	}
	tTodayA := create(tina, diaryBody(x.mapA, d(0), `,"familyNote":"Bring a ruler"`), http.StatusCreated)
	if tTodayA.TeacherName == nil || *tTodayA.TeacherName != "tina" {
		t.Errorf("teacher entry = %+v", tTodayA)
	}
	if r := s.call("PUT", "/daily-diary-entries/"+pTodayA.ID, tina, diaryBody(x.mapA, d(0), `,"taught":"Fractions"`)); r.Code != http.StatusOK {
		t.Errorf("teacher edits today's entry = %d %s", r.Code, r.Body)
	}

	// another section: as if it did not exist
	if r := s.call("GET", "/daily-diary-entries/"+bTodayB.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher other GET = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/daily-diary-entries?classSectionId="+x.mapB, tina, ""); len(decode[diaryPage](t, r).Items) != 0 {
		t.Errorf("teacher other list = %s, want empty", r.Body)
	}
	if r := s.call("PUT", "/daily-diary-entries/"+bTodayB.ID, tina, diaryBody(x.mapB, d(0), "")); r.Code != http.StatusNotFound {
		t.Errorf("teacher other PUT = %d, want 404", r.Code)
	}
	if r := s.call("DELETE", "/daily-diary-entries/"+bTodayB.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher other DELETE = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/daily-diary-entries", tina, diaryBody(x.mapB, d(0), "")); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "classSectionId") {
		t.Errorf("teacher other POST = %d %s, want 400 on classSectionId", r.Code, r.Body)
	}
	if r := s.call("PUT", "/daily-diary-entries/"+tTodayA.ID, tina, diaryBody(x.mapB, d(0), "")); r.Code != http.StatusBadRequest {
		t.Errorf("teacher moves entry to another section = %d %s, want 400", r.Code, r.Body)
	}

	// the day rule: yesterday's entry is closed for everyone, the Admin too
	for name, tok := range map[string]string{"teacher": tina, "admin": boss} {
		if r := s.call("PUT", "/daily-diary-entries/"+bYesterdayA.ID, tok, diaryBody(x.mapA, d(0), "")); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "day_closed") {
			t.Errorf("%s PUT yesterday = %d %s, want 409 day_closed", name, r.Code, r.Body)
		}
		if r := s.call("DELETE", "/daily-diary-entries/"+bYesterdayA.ID, tok, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "day_closed") {
			t.Errorf("%s DELETE yesterday = %d %s, want 409 day_closed", name, r.Code, r.Body)
		}
	}
	if r := s.call("DELETE", "/daily-diary-entries/"+tTodayA.ID, tina, ""); r.Code != http.StatusNoContent {
		t.Errorf("teacher deletes today's entry = %d %s", r.Code, r.Body)
	}

	// filters
	if r := s.call("GET", fmt.Sprintf("/daily-diary-entries?from=%s&to=%s", d(-1), d(-1)), boss, ""); len(decode[diaryPage](t, r).Items) != 1 {
		t.Errorf("from/to = %s, want yesterday's one entry", r.Body)
	}
	if r := s.call("GET", fmt.Sprintf("/daily-diary-entries?date=%s&classSectionId=%s", d(0), x.mapA), boss, ""); len(decode[diaryPage](t, r).Items) != 1 {
		t.Errorf("date + section = %s, want one entry", r.Body)
	}
}
