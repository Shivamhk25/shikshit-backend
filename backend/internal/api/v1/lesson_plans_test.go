package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type lessonPlan struct {
	ID, ClassName, SubjectName, Title, Status string
	TeacherName                               *string
}

type lessonPlanPage struct{ Items []lessonPlan }

func planBody(mapping, subject, title, status, extra string) string {
	return fmt.Sprintf(`{"classSectionId":%q,"subjectId":%q,"title":%q,"status":%q%s}`, mapping, subject, title, status, extra)
}

// TestLessonPlansFollowPermissionsAndOwnScope: the Admin and Principal read and write every plan; the Registrar only
// reads; the Accountant and a user without a role are refused. A teacher (Teacher role, migration 000220) reads the
// published plans of the class sections assigned to them and every plan they wrote (drafts included), never a
// colleague's draft or another section's plan, and changes or deletes only their own.
func TestLessonPlansFollowPermissionsAndOwnScope(t *testing.T) {
	s := newAccessStack(t)
	boss, pria, clerk := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken
	acct, nobody := s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken
	tina, tara := s.signIn(t, "tina").AccessToken, s.signIn(t, "tara").AccessToken
	x := newDiarySetup(t, s, boss)
	d := x.d

	create := func(tok, body string, want int) lessonPlan {
		t.Helper()
		r := s.call("POST", "/lesson-plans", tok, body)
		if r.Code != want {
			t.Fatalf("create %s = %d %s, want %d", body, r.Code, r.Body, want)
		}
		if want != http.StatusCreated {
			return lessonPlan{}
		}
		return decode[lessonPlan](t, r)
	}
	list := func(tok, query string) []lessonPlan {
		t.Helper()
		r := s.call("GET", "/lesson-plans"+query, tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, r.Code, r.Body)
		}
		return decode[lessonPlanPage](t, r).Items
	}

	// permission matrix
	if r := s.call("GET", "/lesson-plans", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		if r := s.call("GET", "/lesson-plans", tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s list = %d, want 403", name, r.Code)
		}
		create(tok, planBody(x.mapA, x.subject, "Fractions", "draft", ""), http.StatusForbidden)
	}
	create(clerk, planBody(x.mapA, x.subject, "Fractions", "draft", ""), http.StatusForbidden)
	bossB := create(boss, planBody(x.mapB, x.subject, "Decimals", "published", fmt.Sprintf(`,"planDate":%q,"period":3`, d(0))), http.StatusCreated)
	if bossB.ClassName != "Class 5 B" || bossB.SubjectName != "Mathematics" || bossB.TeacherName == nil || *bossB.TeacherName != "boss" {
		t.Errorf("created = %+v", bossB)
	}
	priaA := create(pria, planBody(x.mapA, x.subject, "Angles", "published", ""), http.StatusCreated)
	bossADraft := create(boss, planBody(x.mapA, x.subject, "Triangles (draft)", "draft", ""), http.StatusCreated)
	if got := list(clerk, ""); len(got) != 3 {
		t.Errorf("registrar list = %d plans, want all 3", len(got))
	}

	// field rules
	for name, body := range map[string]string{
		"outside_year": planBody(x.mapA, x.subject, "Late", "draft", fmt.Sprintf(`,"planDate":%q`, d(90))),
		"title":        planBody(x.mapA, x.subject, " ", "draft", ""),
		"status":       planBody(x.mapA, x.subject, "Odd", "archived", ""),
	} {
		if r := s.call("POST", "/lesson-plans", boss, body); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), name) {
			t.Errorf("%s = %d %s, want 400 naming it", name, r.Code, r.Body)
		}
	}

	// a teacher with no section assigned sees nothing, and plans nowhere
	if got := list(tina, ""); len(got) != 0 {
		t.Errorf("unassigned teacher list = %d, want 0", len(got))
	}
	for _, name := range []string{"tina", "tara"} {
		var id string
		if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = $2`, s.tenantID, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, id, x.mapA)); r.Code != http.StatusCreated {
			t.Fatalf("assign %s = %d %s", name, r.Code, r.Body)
		}
	}

	// own section: published plans of colleagues, not their drafts
	if got := list(tina, ""); len(got) != 1 || got[0].ID != priaA.ID {
		t.Errorf("teacher list = %+v, want only the published plan of section A", got)
	}
	if r := s.call("GET", "/lesson-plans/"+bossADraft.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher reads a draft of someone else = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/lesson-plans/"+bossB.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher reads another section's plan = %d, want 404", r.Code)
	}
	tinaDraft := create(tina, planBody(x.mapA, x.subject, "Tina's draft", "draft", ""), http.StatusCreated)
	if got := list(tina, ""); len(got) != 2 {
		t.Errorf("teacher list with own draft = %d, want 2", len(got))
	}
	if got := list(tara, ""); len(got) != 1 {
		t.Errorf("colleague list = %d, want the one published plan (Tina's draft stays hidden)", len(got))
	}
	if r := s.call("GET", "/lesson-plans/"+tinaDraft.ID, tara, ""); r.Code != http.StatusNotFound {
		t.Errorf("colleague reads Tina's draft = %d, want 404", r.Code)
	}
	if got := list(boss, "?status=draft"); len(got) != 2 {
		t.Errorf("admin sees %d drafts, want 2", len(got))
	}

	// writes: own plan only, own sections only
	if r := s.call("PUT", "/lesson-plans/"+tinaDraft.ID, tina, planBody(x.mapA, x.subject, "Tina's plan", "published", "")); r.Code != http.StatusOK {
		t.Errorf("author edits = %d %s", r.Code, r.Body)
	}
	for _, c := range []struct{ name, method, id, body string }{
		{"colleague edit", "PUT", tinaDraft.ID, planBody(x.mapA, x.subject, "Mine now", "published", "")},
		{"colleague delete", "DELETE", tinaDraft.ID, ""},
		{"teacher edits an admin's published plan", "PUT", priaA.ID, planBody(x.mapA, x.subject, "Mine now", "published", "")},
		{"teacher deletes an admin's published plan", "DELETE", priaA.ID, ""},
	} {
		tok := tara
		if strings.HasPrefix(c.name, "teacher") {
			tok = tina
		}
		if r := s.call(c.method, "/lesson-plans/"+c.id, tok, c.body); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "not_author") {
			t.Errorf("%s = %d %s, want 409 not_author", c.name, r.Code, r.Body)
		}
	}
	if r := s.call("PUT", "/lesson-plans/"+bossADraft.ID, tina, planBody(x.mapA, x.subject, "Hijack", "published", "")); r.Code != http.StatusNotFound {
		t.Errorf("teacher edits a hidden draft = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/lesson-plans", tina, planBody(x.mapB, x.subject, "Elsewhere", "draft", "")); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "classSectionId") {
		t.Errorf("teacher plans for another section = %d %s, want 400 on classSectionId", r.Code, r.Body)
	}
	if r := s.call("PUT", "/lesson-plans/"+tinaDraft.ID, tina, planBody(x.mapB, x.subject, "Moved", "draft", "")); r.Code != http.StatusBadRequest {
		t.Errorf("teacher moves own plan to another section = %d, want 400", r.Code)
	}
	if r := s.call("PUT", "/lesson-plans/"+tinaDraft.ID, boss, planBody(x.mapA, x.subject, "Admin edit", "published", "")); r.Code != http.StatusOK {
		t.Errorf("admin edits a teacher's plan = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/lesson-plans/"+tinaDraft.ID, tina, ""); r.Code != http.StatusNoContent {
		t.Errorf("author deletes = %d %s", r.Code, r.Body)
	}

	// every change is audited
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND resource_type = 'lesson_plan'`, s.tenantID).Scan(&n); err != nil || n < 7 {
		t.Errorf("audit rows = %d (%v), want one per change", n, err)
	}
}
