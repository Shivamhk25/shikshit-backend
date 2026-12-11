package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestAssignmentSubmissionsStayInTheTeachersSections: a teacher limited to section A lists, reads, changes and deletes
// only the submissions to section A's assignments; section B's answer as if they did not exist, and the teacher cannot
// record one for section B's assignment or a section B student. The Principal reads all and changes none.
func TestAssignmentSubmissionsStayInTheTeachersSections(t *testing.T) {
	f := newAsgFixture(t)
	s := f.s
	pub := `,"maxScore":10,"lifecycle":"published"`
	own := f.create(t, f.teacher, "/assignments", f.assignment(f.mapA, f.day(-2), f.day(5), pub))
	other := f.create(t, f.boss, "/assignments", f.assignment(f.mapB, f.day(-2), f.day(5), pub))
	sub := func(asg, kid, extra string) string {
		return fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q%s}`, asg, kid, f.day(-1), extra)
	}
	ownSub := f.create(t, f.teacher, "/assignment-submissions", sub(own, f.kidA, `,"obtainedScore":8.5`))
	otherSub := f.create(t, f.boss, "/assignment-submissions", sub(other, f.kidB, ""))

	if n := pageTotal(t, s, f.teacher, "/assignment-submissions"); n != 1 {
		t.Errorf("teacher sees %d submissions, want 1", n)
	}
	if n := pageTotal(t, s, f.boss, "/assignment-submissions"); n != 2 {
		t.Errorf("admin sees %d submissions, want 2", n)
	}
	if r := s.call("GET", "/assignments/"+own, f.teacher, ""); r.Code != http.StatusOK || decode[struct{ SubmissionCount int }](t, r).SubmissionCount != 1 {
		t.Errorf("teacher own assignment = %d %s", r.Code, r.Body)
	}
	for _, o := range [][3]string{
		{"GET", "/assignment-submissions/" + otherSub, ""},
		{"PUT", "/assignment-submissions/" + otherSub, sub(other, f.kidB, `,"stage":"reviewed"`)},
		{"DELETE", "/assignment-submissions/" + otherSub, ""},
	} {
		if r := s.call(o[0], o[1], f.teacher, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("teacher %s %s = %d %s, want 404", o[0], o[1], r.Code, r.Body)
		}
	}
	for name, c := range map[string]struct{ body, field string }{
		"submission to B's assignment":   {sub(other, f.kidB, ""), "assignmentId"},
		"section B student on own":       {sub(own, f.kidB, ""), "studentId"},
		"second submission same student": {sub(own, f.kidA, ""), "studentId"},
	} {
		r := s.call("POST", "/assignment-submissions", f.teacher, c.body)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"`+c.field+`"`) {
			t.Errorf("%s = %d %s, want 400 on %s", name, r.Code, r.Body, c.field)
		}
	}
	if r := s.call("PUT", "/assignment-submissions/"+ownSub, f.teacher, sub(own, f.kidA, `,"obtainedScore":9,"stage":"reviewed","remarks":"Neat work"`)); r.Code != http.StatusOK {
		t.Errorf("teacher update own submission = %d %s", r.Code, r.Body)
	}
	if n := pageTotal(t, s, f.principal, "/assignment-submissions"); n != 2 {
		t.Errorf("principal sees %d submissions, want 2", n)
	}
	if r := s.call("PUT", "/assignment-submissions/"+ownSub, f.principal, sub(own, f.kidA, "")); r.Code != http.StatusForbidden {
		t.Errorf("principal update = %d, want 403", r.Code)
	}
	for name, tok := range map[string]string{"accountant": s.signIn(t, "acct").AccessToken, "parent": f.family(t, "papa", "parent"), "student": f.family(t, "kiddo", "student")} {
		for _, o := range [][3]string{{"GET", "/assignment-submissions", ""}, {"GET", "/assignment-submissions/" + ownSub, ""}, {"POST", "/assignment-submissions", sub(own, f.kidA, "")}, {"DELETE", "/assignment-submissions/" + ownSub, ""}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
}

// TestAssignmentSubmissionRules: a submission needs a published (not draft) assignment, a date not before the assigned
// date and not after today, and a score only when the assignment is scored, not above its maximum. Its assignment and
// student never change. An assignment with submissions cannot be deleted, moved to another section, or given a maximum
// below a recorded score. Submission reads are audited; late is computed from the due date.
func TestAssignmentSubmissionRules(t *testing.T) {
	f := newAsgFixture(t)
	s := f.s
	scored := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-10), f.day(-5), `,"maxScore":10,"lifecycle":"published"`))
	unscored := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-10), f.day(-5), `,"lifecycle":"published"`))
	draft := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-10), f.day(-5), ""))
	sub := func(asg, kid, on, extra string) string {
		return fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q%s}`, asg, kid, on, extra)
	}
	for name, c := range map[string]struct{ body, field string }{
		"draft assignment":     {sub(draft, f.kidA, f.day(-6), ""), "assignmentId"},
		"before assigned":      {sub(scored, f.kidA, f.day(-11), ""), "submittedOn"},
		"in the future":        {sub(scored, f.kidA, f.day(1), ""), "submittedOn"},
		"above max":            {sub(scored, f.kidA, f.day(-6), `,"obtainedScore":10.5`), "obtainedScore"},
		"negative":             {sub(scored, f.kidA, f.day(-6), `,"obtainedScore":-1`), "obtainedScore"},
		"score on unscored":    {sub(unscored, f.kidA, f.day(-6), `,"obtainedScore":3`), "obtainedScore"},
		"unknown student":      {sub(scored, "00000000-0000-0000-0000-000000000000", f.day(-6), ""), "studentId"},
		"bad stage":            {sub(scored, f.kidA, f.day(-6), `,"stage":"graded"`), "stage"},
		"student of section B": {sub(scored, f.kidB, f.day(-6), ""), "studentId"},
	} {
		r := s.call("POST", "/assignment-submissions", f.boss, c.body)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"`+c.field+`"`) {
			t.Errorf("%s = %d %s, want 400 on %s", name, r.Code, r.Body, c.field)
		}
	}
	rec := s.call("POST", "/assignment-submissions", f.boss, sub(scored, f.kidA, f.day(-1), `,"obtainedScore":10`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		ID, Stage, StudentName, AssignmentCode, YearCode string
		Late                                             bool
	}](t, rec)
	if got.Stage != "submitted" || got.StudentName != "Asha" || got.AssignmentCode != "ASG-000001" || got.YearCode != "AY-NOW" || !got.Late {
		t.Errorf("created = %+v", got)
	}
	if r := s.call("GET", "/assignment-submissions?late=true&assignmentId="+scored, f.boss, ""); decode[struct{ Page struct{ Total int } }](t, r).Page.Total != 1 {
		t.Errorf("late filter = %s", r.Body)
	}
	one := "/assignment-submissions/" + got.ID
	if r := s.call("PUT", one, f.boss, sub(unscored, f.kidA, f.day(-1), "")); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"cannot_change"`) {
		t.Errorf("change assignment = %d %s", r.Code, r.Body)
	}
	asg := "/assignments/" + scored
	for name, c := range map[string]struct{ body, code string }{
		"move to section B": {f.assignment(f.mapB, f.day(-10), f.day(-5), `,"maxScore":10,"lifecycle":"published"`), "has_submissions"},
		"max below score":   {f.assignment(f.mapA, f.day(-10), f.day(-5), `,"maxScore":5,"lifecycle":"published"`), "below_scores"},
		"drop the maximum":  {f.assignment(f.mapA, f.day(-10), f.day(-5), `,"lifecycle":"published"`), "has_scores"},
		"close it":          {f.assignment(f.mapA, f.day(-10), f.day(-5), `,"maxScore":10,"lifecycle":"closed"`), ""},
	} {
		r := s.call("PUT", asg, f.boss, c.body)
		if c.code == "" {
			if r.Code != http.StatusOK {
				t.Errorf("%s = %d %s, want 200", name, r.Code, r.Body)
			}
			continue
		}
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"`+c.code+`"`) {
			t.Errorf("%s = %d %s, want 400 %s", name, r.Code, r.Body, c.code)
		}
	}
	if r := s.call("DELETE", asg, f.boss, ""); r.Code != http.StatusConflict {
		t.Errorf("delete with submissions = %d, want 409", r.Code)
	}
	if r := s.call("GET", one, f.principal, ""); r.Code != http.StatusOK {
		t.Errorf("principal view = %d", r.Code)
	}
	if r := s.call("DELETE", one, f.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete submission = %d", r.Code)
	}
	if r := s.call("DELETE", asg, f.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete without submissions = %d", r.Code)
	}
	var writes, reads int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action IN ('assignment_submissions.create','assignment_submissions.delete')),
		count(*) FILTER (WHERE action IN ('assignment_submissions.list','assignment_submissions.view')) FROM audit_log WHERE resource_type = 'assignment_submission'`).Scan(&writes, &reads)
	if writes != 2 || reads < 2 {
		t.Errorf("audit rows: writes = %d (want 2), reads = %d (want at least 2)", writes, reads)
	}
}
