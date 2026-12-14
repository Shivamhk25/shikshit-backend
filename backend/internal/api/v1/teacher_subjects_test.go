package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type tsMapping struct {
	ID, ClassSectionID, ClassName, SubjectName, TeacherName, TeacherID string
	PeriodsPerWeek                                                     *int
}

type tsPage struct{ Items []tsMapping }

// TestTeacherSubjectMappingsFollowPermissionsScopeAndRules: the Admin and Principal write; the Registrar only reads; the
// Accountant and a user with no role are refused. A teacher (class-section scope) reads only the rows of their own
// sections, answers 404 for another section's row, and cannot write. A subject must be mapped to the class first, the
// teacher must be an active user, and the same teacher cannot take the same subject in a section twice.
func TestTeacherSubjectMappingsFollowPermissionsScopeAndRules(t *testing.T) {
	s := newAccessStack(t)
	boss, pria, clerk := s.signIn(t, "boss").AccessToken, s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken
	acct, nobody, tina := s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken, s.signIn(t, "tina").AccessToken
	x := newDiarySetup(t, s, boss)
	userID := func(name string) string {
		var id string
		if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = $2`, s.tenantID, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	tinaID := userID("tina")
	body := func(section, subject, teacher, extra string) string {
		return fmt.Sprintf(`{"classSectionId":%q,"subjectId":%q,"teacherId":%q%s}`, section, subject, teacher, extra)
	}
	if r := s.call("POST", "/subject-class-mappings", boss, fmt.Sprintf(`{"yearId":%q,"classId":%q,"subjectId":%q}`, x.year, x.class, x.subject)); r.Code != http.StatusCreated {
		t.Fatalf("map subject = %d %s", r.Code, r.Body)
	}
	other := decode[idBody](t, s.call("POST", "/subjects", boss, `{"code":"ART","name":"Art","category":"core","area":"arts","credits":1}`)).ID

	// permission matrix
	if r := s.call("GET", "/teacher-subject-mappings", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		if r := s.call("GET", "/teacher-subject-mappings", tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s list = %d, want 403", name, r.Code)
		}
		if r := s.call("POST", "/teacher-subject-mappings", tok, body(x.mapA, x.subject, tinaID, "")); r.Code != http.StatusForbidden {
			t.Errorf("%s create = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("POST", "/teacher-subject-mappings", clerk, body(x.mapA, x.subject, tinaID, "")); r.Code != http.StatusForbidden {
		t.Errorf("view-only create = %d, want 403", r.Code)
	}
	r := s.call("POST", "/teacher-subject-mappings", boss, body(x.mapA, x.subject, tinaID, `,"periodsPerWeek":6`))
	if r.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", r.Code, r.Body)
	}
	a := decode[tsMapping](t, r)
	if a.ClassName != "Class 5 A" || a.SubjectName != "Mathematics" || a.TeacherName != "tina" || a.PeriodsPerWeek == nil || *a.PeriodsPerWeek != 6 {
		t.Errorf("created = %+v", a)
	}
	b := decode[tsMapping](t, s.call("POST", "/teacher-subject-mappings", pria, body(x.mapB, x.subject, userID("boss"), "")))
	if b.ID == "" {
		t.Fatal("principal could not create")
	}
	if r := s.call("GET", "/teacher-subject-mappings", clerk, ""); r.Code != http.StatusOK || len(decode[tsPage](t, r).Items) != 2 {
		t.Errorf("registrar list = %d %s, want both rows", r.Code, r.Body)
	}

	// rules
	for name, c := range map[string]struct{ body, want string }{
		"subject not in class": {body(x.mapA, other, tinaID, ""), "not_in_class"},
		"unknown teacher":      {body(x.mapA, x.subject, "00000000-0000-0000-0000-000000000001", ""), "teacherId"},
		"duplicate":            {body(x.mapA, x.subject, tinaID, ""), "duplicate"},
		"load out of range":    {body(x.mapB, x.subject, tinaID, `,"periodsPerWeek":61`), "periodsPerWeek"},
	} {
		if r := s.call("POST", "/teacher-subject-mappings", boss, c.body); r.Code != http.StatusBadRequest && r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), c.want) {
			t.Errorf("%s = %d %s, want an error naming %s", name, r.Code, r.Body, c.want)
		}
	}

	// a teacher with no section sees nothing; with section A sees only A's row, reads only
	if r := s.call("GET", "/teacher-subject-mappings", tina, ""); r.Code != http.StatusOK || len(decode[tsPage](t, r).Items) != 0 {
		t.Errorf("unassigned teacher list = %d %s, want empty", r.Code, r.Body)
	}
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/teacher-subject-mappings", tina, ""); r.Code != http.StatusOK || len(decode[tsPage](t, r).Items) != 1 || decode[tsPage](t, r).Items[0].ID != a.ID {
		t.Errorf("teacher list = %d %s, want only section A", r.Code, r.Body)
	}
	if r := s.call("GET", "/teacher-subject-mappings/"+a.ID, tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher own GET = %d", r.Code)
	}
	if r := s.call("GET", "/teacher-subject-mappings/"+b.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher other GET = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/teacher-subject-mappings", tina, body(x.mapA, x.subject, userID("clerk"), "")); r.Code != http.StatusForbidden {
		t.Errorf("teacher create = %d, want 403", r.Code)
	}
	if r := s.call("DELETE", "/teacher-subject-mappings/"+a.ID, tina, ""); r.Code != http.StatusForbidden {
		t.Errorf("teacher delete = %d, want 403", r.Code)
	}

	// edit, delete, audit
	if r := s.call("PUT", "/teacher-subject-mappings/"+a.ID, boss, body(x.mapA, x.subject, tinaID, `,"periodsPerWeek":4`)); r.Code != http.StatusOK {
		t.Errorf("update = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/teacher-subject-mappings/"+b.ID, boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("GET", "/teacher-subject-mappings/"+b.ID, boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted GET = %d, want 404", r.Code)
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'teacher_subject_mappings.%'`).Scan(&n); err != nil || n < 4 {
		t.Errorf("audit rows = %d (%v), want at least 4 (2 creates, update, delete)", n, err)
	}
}
