package submissions_test

import (
	"errors"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/asgtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/assignments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/submissions"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
)

// TestAnotherInstituteSeesNoSubmissions: another institute lists none of alpha's submissions and cannot read or delete
// one; a caller limited to no class section sees none either. Every list is audited.
func TestAnotherInstituteSeesNoSubmissions(t *testing.T) {
	f := modtest.New(t)
	w := asgtest.Arrange(t, f)
	alpha, bravo := modtest.In(f.Alpha), modtest.In(f.Bravo)
	top, score := 10.0, 7.5
	a, err := assignments.Service{DB: f.App}.Create(alpha, f.Actor, assignments.Input{ClassSectionID: w.Mapping, SubjectID: w.Subject, TeacherID: f.Actor.UserID,
		Title: "Fractions", AssignedOn: "2026-07-01", DueOn: "2026-07-05", MaxScore: &top, Lifecycle: "published"})
	if err != nil {
		t.Fatal(err)
	}
	ss := submissions.Service{DB: f.App}
	sub, err := ss.Create(alpha, f.Actor, submissions.Input{AssignmentID: a.ID, StudentID: w.Student, SubmittedOn: "2026-07-04", ObtainedScore: &score})
	if err != nil {
		t.Fatal(err)
	}
	if sub.ObtainedScore == nil || *sub.ObtainedScore != 7.5 || sub.Late || sub.StudentName != "Asha" {
		t.Errorf("submission = %+v", sub)
	}
	q := crud.ListQuery{Page: 1, Size: 25, OrderBy: "created_at"}
	if p, err := ss.ListAudited(bravo, f.Actor, q, submissions.Filter{}); err != nil || p.Total != 0 {
		t.Errorf("bravo submissions = %+v, %v", p, err)
	}
	if _, err := ss.View(bravo, f.Actor, sub.ID); !errors.Is(err, submissions.ErrNotFound) {
		t.Errorf("bravo view = %v", err)
	}
	if err := ss.Delete(bravo, f.Actor, sub.ID); !errors.Is(err, submissions.ErrNotFound) {
		t.Errorf("bravo delete = %v", err)
	}
	if p, err := ss.ListAudited(scope.WithClassSections(alpha, nil), f.Actor, q, submissions.Filter{}); err != nil || p.Total != 0 {
		t.Errorf("no sections = %+v, %v", p, err)
	}
	if p, err := ss.ListAudited(scope.WithClassSections(alpha, []string{w.Mapping}), f.Actor, q, submissions.Filter{}); err != nil || p.Total != 1 {
		t.Errorf("own section = %+v, %v", p, err)
	}
	if n := f.AuditCount(t, "assignment_submissions.list"); n != 3 {
		t.Errorf("list audits = %d, want 3", n)
	}
}
