package assignments_test

import (
	"errors"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/asgtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/assignments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
)

// TestAnotherInstituteSeesNothing: row-level security and the composite tenant keys keep one institute's assignments away
// from another: lists are empty, reads, changes and deletes are "not found", and another institute's
// class section cannot be used. An empty class-section limit sees nothing.
func TestAnotherInstituteSeesNothing(t *testing.T) {
	f := modtest.New(t)
	w := asgtest.Arrange(t, f)
	mapping, subject := w.Mapping, w.Subject
	top := 10.0
	in := assignments.Input{ClassSectionID: mapping, SubjectID: subject, TeacherID: f.Actor.UserID, Title: "Fractions", AssignedOn: "2026-07-01",
		DueOn: "2026-07-05", MaxScore: &top, Lifecycle: "published"}
	as := assignments.Service{DB: f.App}
	alpha, bravo := modtest.In(f.Alpha), modtest.In(f.Bravo)
	a, err := as.Create(alpha, f.Actor, in)
	if err != nil {
		t.Fatal(err)
	}

	q := crud.ListQuery{Page: 1, Size: 25, OrderBy: "created_at"}
	if p, err := as.List(bravo, q, assignments.Filter{}); err != nil || p.Total != 0 {
		t.Errorf("bravo assignments = %+v, %v", p, err)
	}
	if _, err := as.Get(bravo, a.ID); !errors.Is(err, assignments.ErrNotFound) {
		t.Errorf("bravo get = %v", err)
	}
	if _, err := as.Update(bravo, f.Actor, a.ID, in); !errors.Is(err, assignments.ErrNotFound) {
		t.Errorf("bravo update = %v", err)
	}
	if err := as.Delete(bravo, f.Actor, a.ID); !errors.Is(err, assignments.ErrNotFound) {
		t.Errorf("bravo delete = %v", err)
	}
	var fe crud.FieldErrors
	if _, err := as.Create(bravo, f.Actor, in); !errors.As(err, &fe) || fe[0].Field != "classSectionId" {
		t.Errorf("bravo create with alpha's section = %v", err)
	}

	// a caller limited to no class section sees nothing and cannot write
	none := scope.WithClassSections(alpha, nil)
	if p, err := as.List(none, q, assignments.Filter{}); err != nil || p.Total != 0 {
		t.Errorf("no sections: %+v, %v", p, err)
	}
	if _, err := as.Get(none, a.ID); !errors.Is(err, assignments.ErrNotFound) {
		t.Errorf("no sections get = %v", err)
	}
	mine := scope.WithClassSections(alpha, []string{mapping})
	if p, err := as.List(mine, q, assignments.Filter{}); err != nil || p.Total != 1 {
		t.Errorf("own section: %+v, %v", p, err)
	}
}

func TestNormaliseChecksScoresAndDates(t *testing.T) {
	ok := func(v float64) *float64 { return &v }
	base := assignments.Input{ClassSectionID: "11111111-1111-1111-1111-111111111111", SubjectID: "11111111-1111-1111-1111-111111111111",
		TeacherID: "11111111-1111-1111-1111-111111111111", Title: "T", AssignedOn: "2026-07-01", DueOn: "2026-07-01"}
	if got, err := assignments.Normalise(base); err != nil || got.AssignmentType != "homework" || got.Lifecycle != "draft" || got.Status != "active" {
		t.Errorf("defaults = %+v, %v", got, err)
	}
	for name, m := range map[string]*float64{"zero": ok(0), "three decimals": ok(1.005), "too big": ok(100000)} {
		in := base
		in.MaxScore = m
		if _, err := assignments.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	in := base
	in.MaxScore = ok(12.25)
	if _, err := assignments.Normalise(in); err != nil {
		t.Errorf("12.25 refused: %v", err)
	}
	in.DueOn = "2026-06-30"
	if _, err := assignments.Normalise(in); err == nil {
		t.Error("due before assigned accepted")
	}
}
