package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// hwFixture builds on asgFixture: "papa" is the parent account of Asha (kidA, section A), "mama" the parent of
// Meera (kidB, section B), "asha" is Asha's own student account, and "peek" is a parent of Asha whose role may only
// view homework.
type hwFixture struct {
	asgFixture
	papa, mama, pupil, peek string
	papaID                  string
}

func newHwFixture(t *testing.T) hwFixture {
	t.Helper()
	f := hwFixture{asgFixture: newAsgFixture(t)}
	s := f.s
	hash, _ := identity.HashPassword(password)
	account := func(name, personType, personID, role string) (string, string) {
		t.Helper()
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id)
			VALUES ($1, $2::text, $2::text, 'active', $3, $4::text, $5::uuid) RETURNING id::text`, s.tenantID, name, hash, personType, personID).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2::uuid, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
			t.Fatal(err)
		}
		return uid, s.signIn(t, name).AccessToken
	}
	guardian := func(name, kid string) string {
		t.Helper()
		var gid string
		if err := s.adm.QueryRow(bg, `INSERT INTO guardians (tenant_id, name, phone) VALUES ($1, $2::text, '9876543210') RETURNING id::text`, s.tenantID, name).Scan(&gid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO student_guardians (tenant_id, student_id, guardian_id, relation) VALUES ($1, $2::uuid, $3::uuid, 'father')`, s.tenantID, kid, gid); err != nil {
			t.Fatal(err)
		}
		return gid
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'peeker', 'peeker')`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code) SELECT $1, id, 'slf.homework_and.view' FROM roles WHERE tenant_id = $1 AND code = 'peeker'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	f.papaID, f.papa = account("papa", "guardian", guardian("Papa", f.kidA), "parent")
	_, f.mama = account("mama", "guardian", guardian("Mama", f.kidB), "parent")
	_, f.pupil = account("asha", "student", f.kidA, "student")
	_, f.peek = account("peek", "guardian", guardian("Peek", f.kidA), "peeker")
	return f
}

type myAssignment struct {
	ID, Title, SubjectName, DueOn string
	AllowLate, AllowChanges       bool
	Instructions                  *string
	Submission                    *struct {
		Status, SubmittedAt string
		Late                bool
		Score, MaxScore     *float64
		Feedback, Text      *string
	}
}

func (f hwFixture) list(t *testing.T, tok, kid, status string) []myAssignment {
	t.Helper()
	r := f.s.call("GET", "/me/assignments?studentId="+kid+"&status="+status, tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("list %s = %d %s", status, r.Code, r.Body)
	}
	return decode[struct{ Items []myAssignment }](t, r).Items
}

func handIn(kid, text string) string { return fmt.Sprintf(`{"studentId":%q,"text":%q}`, kid, text) }

func subPath(id string) string { return "/me/assignments/" + id + "/submission" }

// TestHomeworkFollowsThePermissionMatrixAndTheChildsSection: a parent and the student see only published (and closed)
// assignments of the child's current class section; drafts, inactive ones and other sections' never. Another family's
// child, a malformed id and an assignment outside the section answer 404; staff without slf permissions 403, the Admin
// (who holds every permission but is no one's parent) 404; a role that may only view cannot hand in (403).
func TestHomeworkFollowsThePermissionMatrixAndTheChildsSection(t *testing.T) {
	f := newHwFixture(t)
	s := f.s
	pub := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-2), f.day(5), `,"maxScore":10,"lifecycle":"published","instructions":"Pages 4 and 5"`))
	closed := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-9), f.day(-3), `,"lifecycle":"closed"`))
	draft := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-2), f.day(5), ""))
	inactive := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-2), f.day(5), `,"lifecycle":"published","status":"inactive"`))
	other := f.create(t, f.boss, "/assignments", f.assignment(f.mapB, f.day(-2), f.day(5), `,"lifecycle":"published"`))

	for name, tok := range map[string]string{"parent": f.papa, "student": f.pupil, "view-only parent": f.peek} {
		got := f.list(t, tok, f.kidA, "all")
		if len(got) != 2 || got[0].ID != pub || got[1].ID != closed || got[0].SubjectName != "Mathematics" || got[0].Instructions != nil || got[0].Submission != nil {
			t.Errorf("%s list = %+v, want pub then closed", name, got)
		}
	}
	if got := f.list(t, f.mama, f.kidB, ""); len(got) != 1 || got[0].ID != other {
		t.Errorf("other parent list = %+v", got)
	}
	r := s.call("GET", "/me/assignments/"+pub+"?studentId="+f.kidA, f.papa, "")
	if r.Code != http.StatusOK || decode[myAssignment](t, r).Instructions == nil || *decode[myAssignment](t, r).Instructions != "Pages 4 and 5" {
		t.Errorf("get pub = %d %s", r.Code, r.Body)
	}
	for _, o := range []struct{ name, method, path, tok, body string }{
		{"other family's child list", "GET", "/me/assignments?studentId=" + f.kidB, f.papa, ""},
		{"student lists a classmate", "GET", "/me/assignments?studentId=" + f.kidB, f.pupil, ""},
		{"malformed id", "GET", "/me/assignments?studentId=nope", f.papa, ""},
		{"admin is no one's parent", "GET", "/me/assignments?studentId=" + f.kidA, f.boss, ""},
		{"draft", "GET", "/me/assignments/" + draft + "?studentId=" + f.kidA, f.papa, ""},
		{"inactive", "GET", "/me/assignments/" + inactive + "?studentId=" + f.kidA, f.papa, ""},
		{"other section", "GET", "/me/assignments/" + other + "?studentId=" + f.kidA, f.papa, ""},
		{"other section, its child", "GET", "/me/assignments/" + other + "?studentId=" + f.kidB, f.papa, ""},
		{"hand in for another family", "PUT", subPath(other), f.papa, handIn(f.kidB, "mine")},
		{"hand in outside the section", "PUT", subPath(other), f.papa, handIn(f.kidA, "mine")},
		{"hand in to a draft", "PUT", subPath(draft), f.papa, handIn(f.kidA, "mine")},
		{"malformed assignment", "PUT", subPath("nope"), f.papa, handIn(f.kidA, "mine")},
	} {
		if r := s.call(o.method, o.path, o.tok, o.body); r.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", o.name, r.Code, r.Body)
		}
	}
	for name, tok := range map[string]string{"teacher": f.teacher, "accountant": s.signIn(t, "acct").AccessToken, "no role": s.signIn(t, "nobody").AccessToken} {
		for _, o := range [][3]string{{"GET", "/me/assignments?studentId=" + f.kidA, ""}, {"GET", "/me/assignments/" + pub + "?studentId=" + f.kidA, ""}, {"PUT", subPath(pub), handIn(f.kidA, "x")}} {
			if r := s.call(o[0], o[1], tok, o[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, o[0], o[1], r.Code)
			}
		}
	}
	if r := s.call("PUT", subPath(pub), f.peek, handIn(f.kidA, "x")); r.Code != http.StatusForbidden {
		t.Errorf("view-only hand in = %d, want 403", r.Code)
	}
	if r := s.call("GET", "/me/assignments?studentId="+f.kidA+"&status=late", f.papa, ""); r.Code != http.StatusBadRequest {
		t.Errorf("bad status = %d, want 400", r.Code)
	}

	// status filter, and the read audit
	if r := s.call("PUT", subPath(pub), f.papa, handIn(f.kidA, "Done")); r.Code != http.StatusOK {
		t.Fatalf("hand in = %d %s", r.Code, r.Body)
	}
	if due, sub := f.list(t, f.papa, f.kidA, "due"), f.list(t, f.papa, f.kidA, "submitted"); len(due) != 1 || due[0].ID != closed || len(sub) != 1 || sub[0].ID != pub {
		t.Errorf("due = %+v, submitted = %+v", due, sub)
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'slf.homework.list' AND actor_id = $1::uuid AND resource_id = $2`, f.papaID, f.kidA).Scan(&n); err != nil || n < 3 {
		t.Errorf("list audits = %d %v, want at least 3", n, err)
	}

	// with Assignments off the screens do not exist for the family
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'asg'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/me/assignments?studentId="+f.kidA, f.papa, ""); r.Code != http.StatusNotFound {
		t.Errorf("asg off = %d, want 404", r.Code)
	}
}

// TestHomeworkSubmissionRules: one submission per student and assignment, replaced (by the parent or the student)
// until the teacher scores it; replacing needs "allow changes" unless the teacher returned it; after the due date only
// with "allow late", flagged late; closed assignments take nothing. Staff see the family's work at once in their list,
// and their own edits keep the family's text.
func TestHomeworkSubmissionRules(t *testing.T) {
	f := newHwFixture(t)
	s := f.s
	mk := func(assigned, due int, extra string) string {
		return f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(assigned), f.day(due), `,"lifecycle":"published"`+extra))
	}
	open := mk(-2, 5, `,"maxScore":10,"allowChanges":true`)
	fixed := mk(-2, 5, `,"maxScore":10`)
	lateOK := mk(-10, -2, `,"allowLate":true,"allowChanges":true`)
	lateNo := mk(-10, -2, `,"allowChanges":true`)
	unscored := mk(-2, 5, `,"allowChanges":true`)
	closed := f.create(t, f.boss, "/assignments", f.assignment(f.mapA, f.day(-2), f.day(5), `,"lifecycle":"closed","allowChanges":true`))

	submit := func(tok, id, text string, want int, code string) myAssignment {
		t.Helper()
		r := s.call("PUT", subPath(id), tok, handIn(f.kidA, text))
		if r.Code != want || (code != "" && !strings.Contains(r.Body.String(), `"code":"`+code+`"`)) {
			t.Fatalf("submit %s = %d %s, want %d %s", id, r.Code, r.Body, want, code)
		}
		if want != http.StatusOK {
			return myAssignment{}
		}
		return decode[myAssignment](t, r)
	}
	type staffRow struct {
		ID, StudentID, SubmittedOn, Stage, Source string
		Late                                      bool
		Text                                      *string
	}
	staff := func(id string) []staffRow {
		t.Helper()
		r := s.call("GET", "/assignment-submissions?assignmentId="+id, f.teacher, "")
		if r.Code != http.StatusOK {
			t.Fatalf("staff list = %d %s", r.Code, r.Body)
		}
		return decode[struct{ Items []staffRow }](t, r).Items
	}

	a := submit(f.papa, open, "  First try  ", http.StatusOK, "")
	if p := a.Submission; p == nil || p.Status != "submitted" || p.Late || p.Text == nil || *p.Text != "First try" || p.MaxScore == nil || *p.MaxScore != 10 || p.SubmittedAt == "" {
		t.Errorf("first hand in = %+v", a.Submission)
	}
	submit(f.pupil, open, "Second try", http.StatusOK, "")
	rows := staff(open)
	if len(rows) != 1 || rows[0].StudentID != f.kidA || rows[0].Source != "family" || rows[0].Text == nil || *rows[0].Text != "Second try" || rows[0].SubmittedOn != f.day(0) || rows[0].Late {
		t.Fatalf("staff rows = %+v, want one family row with the replaced text", rows)
	}
	// the teacher scores it: the family's text stays, and it can no longer be replaced
	if r := s.call("PUT", "/assignment-submissions/"+rows[0].ID, f.teacher, fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q,"obtainedScore":8,"remarks":"Good"}`, open, f.kidA, f.day(0))); r.Code != http.StatusOK {
		t.Fatalf("teacher score = %d %s", r.Code, r.Body)
	}
	if rows := staff(open); len(rows) != 1 || rows[0].Text == nil || *rows[0].Text != "Second try" || rows[0].Source != "family" {
		t.Errorf("after scoring staff rows = %+v", rows)
	}
	submit(f.papa, open, "Third try", http.StatusConflict, "already_scored")
	if got := f.list(t, f.papa, f.kidA, "submitted"); len(got) != 1 || got[0].Submission.Score == nil || *got[0].Submission.Score != 8 || *got[0].Submission.Feedback != "Good" {
		t.Errorf("scored list = %+v", got)
	}

	// "reviewed" without a score also counts as scored
	submit(f.papa, unscored, "Essay", http.StatusOK, "")
	id := staff(unscored)[0].ID
	if r := s.call("PUT", "/assignment-submissions/"+id, f.teacher, fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q,"stage":"reviewed"}`, unscored, f.kidA, f.day(0))); r.Code != http.StatusOK {
		t.Fatalf("teacher review = %d %s", r.Code, r.Body)
	}
	submit(f.papa, unscored, "Essay 2", http.StatusConflict, "already_scored")

	// without "allow changes" the work stays as handed in, until the teacher returns it
	submit(f.papa, fixed, "Once", http.StatusOK, "")
	submit(f.papa, fixed, "Twice", http.StatusConflict, "changes_not_allowed")
	id = staff(fixed)[0].ID
	if r := s.call("PUT", "/assignment-submissions/"+id, f.teacher, fmt.Sprintf(`{"assignmentId":%q,"studentId":%q,"submittedOn":%q,"stage":"returned"}`, fixed, f.kidA, f.day(0))); r.Code != http.StatusOK {
		t.Fatalf("teacher return = %d %s", r.Code, r.Body)
	}
	if a := submit(f.papa, fixed, "Redone", http.StatusOK, ""); a.Submission.Status != "submitted" || *a.Submission.Text != "Redone" {
		t.Errorf("redo = %+v", a.Submission)
	}

	// past the due date: taken and flagged late only when late work is allowed
	if a := submit(f.pupil, lateOK, "Sorry, late", http.StatusOK, ""); !a.Submission.Late {
		t.Errorf("late hand in not flagged: %+v", a.Submission)
	}
	if rows := staff(lateOK); len(rows) != 1 || !rows[0].Late {
		t.Errorf("staff late rows = %+v", rows)
	}
	submit(f.papa, lateNo, "Too late", http.StatusConflict, "closed")
	submit(f.papa, closed, "Closed", http.StatusConflict, "closed")
	if len(staff(lateNo))+len(staff(closed)) != 0 {
		t.Error("refused hand-ins left rows")
	}

	// the text is required and bounded
	submit(f.papa, unscored, "   ", http.StatusBadRequest, "")
	submit(f.papa, lateOK, strings.Repeat("a", 4001), http.StatusBadRequest, "")
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action IN ('assignment_submissions.create', 'assignment_submissions.update') AND actor_id = $1::uuid`, f.papaID).Scan(&n); err != nil || n != 4 {
		t.Errorf("hand-in audits = %d %v, want 4", n, err)
	}
}
