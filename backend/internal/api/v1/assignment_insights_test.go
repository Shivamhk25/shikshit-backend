package apiv1_test

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
)

type asgFigures struct {
	Assignments, Recipients, Submitted, Late, PendingReview, Scored int
	SubmissionBp, AverageScoreBp                                    *int
}

type asgSlice struct {
	ID, Name string
	Figures  asgFigures
	Drafts   *int
}

type asgDashboard struct {
	YearID                               string
	Figures                              asgFigures
	ByClassSection, ByTeacher, BySubject []asgSlice
	Recent                               []struct {
		ID, Code, DueOn string
		Figures         asgFigures
	}
}

func bp(p *int) string {
	if p == nil {
		return "nil"
	}
	return fmt.Sprint(*p)
}

// asgInsightsWorld is section A (two students) and section B (one), Mathematics and Science, and these assignments:
// A1 section A maths, published, max 10, due -5: Asha on time scored 8 reviewed, Ravi late scored 5 submitted;
// A2 section A science, closed, no maximum, due -1: Asha on time, submitted;
// A3 section B maths, published, max 20, due -2: Meera late scored 15 returned;
// a draft and an inactive assignment with submissions, which must not count.
type asgInsightsWorld struct {
	asgFixture
	science, ravi, classID, secA, secB string
	a1, a2, a3                         string
}

func newAsgInsightsWorld(t *testing.T) asgInsightsWorld {
	t.Helper()
	w := asgInsightsWorld{asgFixture: newAsgFixture(t)}
	s := w.s
	if err := s.adm.QueryRow(bg, `SELECT class_id::text, section_id::text FROM class_section_mappings WHERE id = $1`, w.mapA).Scan(&w.classID, &w.secA); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `SELECT section_id::text FROM class_section_mappings WHERE id = $1`, w.mapB).Scan(&w.secB); err != nil {
		t.Fatal(err)
	}
	w.science = w.create(t, w.boss, "/subjects", `{"code":"SCI","name":"Science","category":"core","area":"science"}`)
	w.ravi = w.create(t, w.boss, "/students", `{"registrationCode":"R-9","firstName":"Ravi","gender":"male","dateOfBirth":"2015-03-01"}`)
	w.create(t, w.boss, "/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, w.ravi, w.year, w.classID, w.secA))
	asg := func(section, subject string, assigned, due int, extra string) string {
		return fmt.Sprintf(`{"classSectionId":%q,"subjectId":%q,"teacherId":%q,"title":"Work","assignedOn":%q,"dueOn":%q%s}`,
			section, subject, w.teacherID, w.day(assigned), w.day(due), extra)
	}
	sub := func(a, kid string, on int, extra string) {
		t.Helper()
		w.create(t, w.boss, "/assignment-submissions", fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q%s}`, a, kid, w.day(on), extra))
	}
	w.a1 = w.create(t, w.boss, "/assignments", asg(w.mapA, w.subject, -10, -5, `,"maxScore":10,"lifecycle":"published"`))
	sub(w.a1, w.kidA, -6, `,"obtainedScore":8,"stage":"reviewed"`)
	sub(w.a1, w.ravi, -3, `,"obtainedScore":5`)
	w.a2 = w.create(t, w.boss, "/assignments", asg(w.mapA, w.science, -4, -1, `,"lifecycle":"closed"`))
	sub(w.a2, w.kidA, -1, "")
	// a submission recorded by mistake and deleted does not count
	removed := w.create(t, w.boss, "/assignment-submissions", fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q}`, w.a2, w.ravi, w.day(0)))
	if r := s.call("DELETE", "/assignment-submissions/"+removed, w.boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete submission = %d %s", r.Code, r.Body)
	}
	w.a3 = w.create(t, w.boss, "/assignments", asg(w.mapB, w.subject, -6, -2, `,"maxScore":20,"lifecycle":"published"`))
	sub(w.a3, w.kidB, -1, `,"obtainedScore":15,"stage":"returned"`)
	// a draft that once had a submission, and a withdrawn (inactive) one: neither counts
	draft := w.create(t, w.boss, "/assignments", asg(w.mapA, w.subject, -4, -3, `,"maxScore":10,"lifecycle":"published"`))
	sub(draft, w.ravi, -3, `,"obtainedScore":1`)
	if r := s.call("PUT", "/assignments/"+draft, w.boss, asg(w.mapA, w.subject, -4, -3, `,"maxScore":10,"lifecycle":"draft"`)); r.Code != http.StatusOK {
		t.Fatalf("back to draft = %d %s", r.Code, r.Body)
	}
	gone := w.create(t, w.boss, "/assignments", asg(w.mapB, w.subject, -4, -3, `,"maxScore":10,"lifecycle":"published"`))
	sub(gone, w.kidB, -3, `,"obtainedScore":1`)
	if r := s.call("PUT", "/assignments/"+gone, w.boss, asg(w.mapB, w.subject, -4, -3, `,"maxScore":10,"lifecycle":"published","status":"inactive"`)); r.Code != http.StatusOK {
		t.Fatalf("inactive = %d %s", r.Code, r.Body)
	}
	return w
}

func (w asgInsightsWorld) dashboard(t *testing.T, tok, query string) asgDashboard {
	t.Helper()
	r := w.s.call("GET", "/assignment-insights/dashboard?yearId="+w.year+query, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("dashboard %s = %d %s", query, r.Code, r.Body)
	}
	return decode[asgDashboard](t, r)
}

// fromLists works the figures out from the assignments, submissions and enrollments lists for the same filters, as a
// person following the drill-downs would. query uses the list names (dueFrom, dueTo, classSectionId, subjectId).
func (w asgInsightsWorld) fromLists(t *testing.T, tok, query string) asgFigures {
	t.Helper()
	s := w.s
	base := "yearId=" + w.year + "&counted=true&pageSize=100" + query
	r := s.call("GET", "/assignments?"+base, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("assignments list = %d %s", r.Code, r.Body)
	}
	as := decode[struct {
		Items []struct {
			ID, ClassSectionID string
			MaxScore           *float64
		}
		Page struct{ Total int }
	}](t, r)
	maxOf := map[string]*float64{}
	var f asgFigures
	f.Assignments = as.Page.Total
	enrolled := map[string]int{}
	for _, a := range as.Items {
		maxOf[a.ID] = a.MaxScore
		sec := map[string]string{w.mapA: w.secA, w.mapB: w.secB}[a.ClassSectionID]
		if _, ok := enrolled[sec]; !ok {
			enrolled[sec] = pageTotal(t, s, w.boss, fmt.Sprintf("/student-enrollments?yearId=%s&classId=%s&sectionId=%s&status=enrolled", w.year, w.classID, sec))
		}
		f.Recipients += enrolled[sec]
	}
	f.Submitted = pageTotal(t, s, tok, "/assignment-submissions?"+base)
	f.Late = pageTotal(t, s, tok, "/assignment-submissions?late=true&"+base)
	f.PendingReview = pageTotal(t, s, tok, "/assignment-submissions?stage=submitted&"+base)
	subs := decode[struct {
		Items []struct {
			AssignmentID  string
			ObtainedScore *float64
		}
	}](t, s.call("GET", "/assignment-submissions?"+base, tok, ""))
	sum := 0.0
	for _, x := range subs.Items {
		if m := maxOf[x.AssignmentID]; m != nil && x.ObtainedScore != nil {
			f.Scored++
			sum += *x.ObtainedScore / *m
		}
	}
	if f.Recipients > 0 {
		v := f.Submitted * 10000 / f.Recipients
		f.SubmissionBp = &v
	}
	if f.Scored > 0 {
		v := int(sum / float64(f.Scored) * 10000)
		f.AverageScoreBp = &v
	}
	return f
}

func sameFigures(a, b asgFigures) bool {
	return a.Assignments == b.Assignments && a.Recipients == b.Recipients && a.Submitted == b.Submitted && a.Late == b.Late &&
		a.PendingReview == b.PendingReview && a.Scored == b.Scored && bp(a.SubmissionBp) == bp(b.SubmissionBp) && bp(a.AverageScoreBp) == bp(b.AverageScoreBp)
}

// TestAssignmentInsightsCountWhatTheListsShow: the school figures are worked out by hand from the world; for every
// filter the figures equal what the assignments, submissions and enrollments lists show for the same filters; drafts
// and inactive assignments do not count; the slices add up to the totals.
func TestAssignmentInsightsCountWhatTheListsShow(t *testing.T) {
	w := newAsgInsightsWorld(t)
	all := w.dashboard(t, w.boss, "")
	// 3 counted; recipients 2 + 2 + 1; 4 submissions, Ravi on A1 and Meera on A3 late, two still at "submitted";
	// scored 8/10, 5/10, 15/20 -> mean 0.68333 -> 6833 bp; 4 / 5 submitted -> 8000 bp
	want := asgFigures{Assignments: 3, Recipients: 5, Submitted: 4, Late: 2, PendingReview: 2, Scored: 3}
	if f := all.Figures; f.Assignments != want.Assignments || f.Recipients != want.Recipients || f.Submitted != want.Submitted || f.Late != want.Late ||
		f.PendingReview != want.PendingReview || f.Scored != want.Scored || bp(f.SubmissionBp) != "8000" || bp(f.AverageScoreBp) != "6833" {
		t.Errorf("school = %+v submission %s average %s", f, bp(f.SubmissionBp), bp(f.AverageScoreBp))
	}
	for name, q := range map[string][2]string{
		"everything":    {"", ""},
		"section A":     {"&classSectionId=" + w.mapA, "&classSectionId=" + w.mapA},
		"section B":     {"&classSectionId=" + w.mapB, "&classSectionId=" + w.mapB},
		"mathematics":   {"&subjectId=" + w.subject, "&subjectId=" + w.subject},
		"science":       {"&subjectId=" + w.science, "&subjectId=" + w.science},
		"due -5 to -2":  {"&from=" + w.day(-5) + "&to=" + w.day(-2), "&dueFrom=" + w.day(-5) + "&dueTo=" + w.day(-2)},
		"due from -2":   {"&from=" + w.day(-2), "&dueFrom=" + w.day(-2)},
		"A maths to -3": {"&classSectionId=" + w.mapA + "&subjectId=" + w.subject + "&to=" + w.day(-3), "&classSectionId=" + w.mapA + "&subjectId=" + w.subject + "&dueTo=" + w.day(-3)},
	} {
		got, lists := w.dashboard(t, w.boss, q[0]).Figures, w.fromLists(t, w.boss, q[1])
		if !sameFigures(got, lists) {
			t.Errorf("%s: insights %+v (%s, %s) lists %+v (%s, %s)", name, got, bp(got.SubmissionBp), bp(got.AverageScoreBp), lists, bp(lists.SubmissionBp), bp(lists.AverageScoreBp))
		}
	}
	// the lists' counted=false shows exactly what the figures leave out
	if n := pageTotal(t, w.s, w.boss, "/assignments?counted=false&yearId="+w.year); n != 2 {
		t.Errorf("not counted = %d, want the draft and the inactive one", n)
	}
	for name, slices := range map[string][]asgSlice{"class section": all.ByClassSection, "teacher": all.ByTeacher, "subject": all.BySubject} {
		var sum asgFigures
		for _, sl := range slices {
			sum.Assignments += sl.Figures.Assignments
			sum.Submitted += sl.Figures.Submitted
			sum.Recipients += sl.Figures.Recipients
			sum.Late += sl.Figures.Late
		}
		if sum.Assignments != 3 || sum.Submitted != 4 || sum.Recipients != 5 || sum.Late != 2 {
			t.Errorf("by %s sums to %+v", name, sum)
		}
	}
	if len(all.ByClassSection) != 2 || all.ByClassSection[0].ID != w.mapA || all.ByClassSection[0].Name != "Class 5 Section A" || all.ByClassSection[0].Figures.Assignments != 2 {
		t.Errorf("by class section = %+v", all.ByClassSection)
	}
	if len(all.BySubject) != 2 || all.BySubject[0].Name != "Mathematics" || bp(all.BySubject[1].Figures.AverageScoreBp) != "nil" {
		t.Errorf("by subject = %+v", all.BySubject)
	}
	if len(all.Recent) != 3 || all.Recent[0].ID != w.a2 || all.Recent[2].ID != w.a1 {
		t.Errorf("recent = %+v, want A2, A3, A1", all.Recent)
	}

	// trend: the months add up to the year, oldest first
	tr := decode[struct{ Months []asgSlice }](t, w.s.call("GET", "/assignment-insights/trend?yearId="+w.year, w.boss, ""))
	n := 0
	for _, m := range tr.Months {
		n += m.Figures.Assignments
	}
	if n != 3 || !sort.SliceIsSorted(tr.Months, func(i, j int) bool { return tr.Months[i].ID < tr.Months[j].ID }) {
		t.Errorf("trend = %+v", tr.Months)
	}

	// a student who left keeps counting for the work they handed in, so the rate stays at most 100%
	if _, err := w.s.adm.Exec(bg, `UPDATE student_enrollments SET status = 'withdrawn' WHERE student_id = $1`, w.ravi); err != nil {
		t.Fatal(err)
	}
	if f := w.dashboard(t, w.boss, "").Figures; f.Recipients != 4 || bp(f.SubmissionBp) != "10000" {
		t.Errorf("after Ravi left = %+v %s, want 4 recipients (A1 2, A2 1, A3 1)", f, bp(f.SubmissionBp))
	}
}

// TestAssignmentInsightsFollowScope: the stock teacher limited to section A sees section A only, and their figures equal
// their own lists; asking for section B gives nothing. The Principal reads; the Accountant, a user with no role, a
// parent and a student are refused. Bad dates and unknown or missing years are 400.
func TestAssignmentInsightsFollowScope(t *testing.T) {
	w := newAsgInsightsWorld(t)
	s := w.s
	own := w.dashboard(t, w.teacher, "")
	// A1 + A2: recipients 4, submitted 3, Ravi late, 2 pending, scored 8/10 and 5/10 -> 6500 bp; 3 / 4 -> 7500 bp
	if f := own.Figures; f.Assignments != 2 || f.Recipients != 4 || f.Submitted != 3 || f.Late != 1 || f.PendingReview != 2 || f.Scored != 2 ||
		bp(f.SubmissionBp) != "7500" || bp(f.AverageScoreBp) != "6500" || len(own.ByClassSection) != 1 || own.ByClassSection[0].ID != w.mapA {
		t.Errorf("teacher = %+v %s %s", own, bp(f.SubmissionBp), bp(f.AverageScoreBp))
	}
	if lists := w.fromLists(t, w.teacher, ""); !sameFigures(own.Figures, lists) {
		t.Errorf("teacher insights %+v, own lists %+v", own.Figures, lists)
	}
	if other := w.dashboard(t, w.teacher, "&classSectionId="+w.mapB).Figures; other.Assignments != 0 || other.Submitted != 0 || other.SubmissionBp != nil {
		t.Errorf("teacher asking for section B = %+v, want nothing", other)
	}
	if tr := decode[struct{ Months []asgSlice }](t, s.call("GET", "/assignment-insights/trend?yearId="+w.year, w.teacher, "")); len(tr.Months) == 0 {
		t.Errorf("teacher trend empty")
	} else {
		n := 0
		for _, m := range tr.Months {
			n += m.Figures.Assignments
		}
		if n != 2 {
			t.Errorf("teacher trend counts %d assignments, want 2", n)
		}
	}
	if p := w.dashboard(t, w.principal, ""); p.Figures.Assignments != 3 {
		t.Errorf("principal = %+v", p.Figures)
	}
	refused := map[string]string{"accountant": s.signIn(t, "acct").AccessToken, "nobody": s.signIn(t, "nobody").AccessToken,
		"parent": w.family(t, "papa", "parent"), "student": w.family(t, "kiddo", "student")}
	for name, tok := range refused {
		for _, p := range []string{"/assignment-insights/dashboard", "/assignment-insights/trend"} {
			if r := s.call("GET", p+"?yearId="+w.year, tok, ""); r.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d, want 403", name, p, r.Code)
			}
		}
	}
	if r := s.call("GET", "/assignment-insights/dashboard", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, q := range map[string]string{
		"to before from":  "?yearId=" + w.year + "&from=" + w.day(-1) + "&to=" + w.day(-3),
		"unknown year":    "?yearId=00000000-0000-0000-0000-000000000000",
		"no current year": "",
	} {
		if r := s.call("GET", "/assignment-insights/dashboard"+q, w.boss, ""); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, r.Code, r.Body)
		}
	}
	// with a current year, leaving the year out uses it
	if _, err := s.adm.Exec(bg, `UPDATE academic_years SET is_current = true WHERE id = $1`, w.year); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/assignment-insights/dashboard?"+url.Values{"subjectId": {w.subject}}.Encode(), w.boss, ""); r.Code != http.StatusOK ||
		decode[asgDashboard](t, r).YearID != w.year {
		t.Errorf("current year = %d %s", r.Code, r.Body)
	}
}

// TestDraftsPerTeacherAreForSchoolWideCallers (founder answer A-39 d): the Principal and the Admin see each teacher's
// active drafts for the same filters, including a teacher whose only assignments are drafts (zero figures); a teacher
// limited to their class sections gets drafts null on every slice and never sees the other teacher.
func TestDraftsPerTeacherAreForSchoolWideCallers(t *testing.T) {
	w := newAsgInsightsWorld(t) // Tina has one active draft, in section A (and an inactive published one in B)
	s := w.s
	var clerk string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'clerk'`, s.tenantID).Scan(&clerk); err != nil {
		t.Fatal(err)
	}
	draft := func(teacher, extra string) string {
		return fmt.Sprintf(`{"classSectionId":%q,"subjectId":%q,"teacherId":%q,"title":"Plan","assignedOn":%q,"dueOn":%q,"lifecycle":"draft"%s}`,
			w.mapB, w.science, teacher, w.day(1), w.day(4), extra)
	}
	// Clerk: two drafts in section B (science, due +4), and an inactive draft that does not count
	w.create(t, w.boss, "/assignments", draft(clerk, ""))
	w.create(t, w.boss, "/assignments", draft(clerk, ""))
	w.create(t, w.boss, "/assignments", draft(clerk, `,"status":"inactive"`))

	drafts := func(d asgDashboard) map[string]string {
		out := map[string]string{}
		for _, sl := range d.ByTeacher {
			out[sl.ID] = bp(sl.Drafts) + "/" + fmt.Sprint(sl.Figures.Assignments)
		}
		return out
	}
	for name, tok := range map[string]string{"admin": w.boss, "principal": w.principal} {
		got := drafts(w.dashboard(t, tok, ""))
		if len(got) != 2 || got[w.teacherID] != "1/3" || got[clerk] != "2/0" {
			t.Errorf("%s by teacher (drafts/assignments) = %v, want Tina 1/3, clerk 2/0", name, got)
		}
	}
	for name, c := range map[string]struct{ query, tina, clerk string }{
		"section A":   {"&classSectionId=" + w.mapA, "1/2", ""},
		"science":     {"&subjectId=" + w.science, "0/1", "2/0"},
		"due to -2":   {"&to=" + w.day(-2), "1/2", ""},
		"due from +1": {"&from=" + w.day(1), "", "2/0"},
	} {
		got := drafts(w.dashboard(t, w.boss, c.query))
		if got[w.teacherID] != c.tina || got[clerk] != c.clerk {
			t.Errorf("%s: by teacher = %v, want Tina %q clerk %q", name, got, c.tina, c.clerk)
		}
	}
	// the class-section teacher: no draft count anywhere, and the clerk's drafts in section B stay out of sight
	r := s.call("GET", "/assignment-insights/dashboard?yearId="+w.year, w.teacher, "")
	if got := drafts(decode[asgDashboard](t, r)); len(got) != 1 || got[w.teacherID] != "nil/2" || !strings.Contains(r.Body.String(), `"drafts":null`) {
		t.Errorf("teacher by teacher = %v %s, want only themselves with drafts null", got, r.Body)
	}
}
