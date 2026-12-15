package plan_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/onb/plan"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Run(m)) }

var bg = context.Background()

type world struct {
	f     modtest.Fixture
	svc   plan.Service
	ctx   context.Context
	other string // a second active user of alpha
}

// setup enables aca and stu for alpha, and only aca for bravo, then seeds alpha's plan.
func setup(t *testing.T) world {
	t.Helper()
	f := modtest.New(t)
	w := world{f: f, svc: plan.Service{DB: f.App}, ctx: modtest.In(f.Alpha)}
	for _, q := range []string{
		`INSERT INTO tenant_modules (tenant_id, module_code) VALUES ('` + f.Alpha.ID + `', 'aca'), ('` + f.Alpha.ID + `', 'stu'), ('` + f.Bravo.ID + `', 'aca')`,
	} {
		if _, err := f.Admin.Exec(bg, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Admin.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'ravi', 'Ravi', 'active') RETURNING id::text`, f.Alpha.ID).Scan(&w.other); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Seed(w.ctx, f.Actor); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w world) task(t *testing.T, domain, titlePart string) plan.Task {
	t.Helper()
	ts, err := w.svc.List(w.ctx, plan.Filter{Domain: domain})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ts {
		if strings.Contains(x.Title, titlePart) {
			return x
		}
	}
	t.Fatalf("no task %q in %s", titlePart, domain)
	return plan.Task{}
}

func (w world) set(t *testing.T, id, status string) (plan.Task, error) {
	t.Helper()
	return w.svc.Update(w.ctx, w.f.Actor, id, plan.Update{Status: status})
}

func TestSeedCreatesTasksOnlyForEnabledModulesAndOnlyOnce(t *testing.T) {
	w := setup(t)
	ts, _ := w.svc.List(w.ctx, plan.Filter{})
	if len(ts) != 5 { // aca 3 + stu 2
		t.Fatalf("tasks = %d, want 5", len(ts))
	}
	for _, x := range ts {
		if x.Domain != "academic" && x.Domain != "students" {
			t.Errorf("task for a module that is off: %s", x.Domain)
		}
	}
	// edit a task, seed again: nothing is added and the edit survives
	first := w.task(t, "academic", "academic year")
	if _, err := w.svc.Update(w.ctx, w.f.Actor, first.ID, plan.Update{Status: plan.InProgress, AssigneeID: &w.other}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Seed(w.ctx, w.f.Actor); err != nil {
		t.Fatal(err)
	}
	if again, _ := w.svc.List(w.ctx, plan.Filter{}); len(again) != 5 {
		t.Errorf("tasks after second seed = %d", len(again))
	}
	if got := w.task(t, "academic", "academic year"); got.Status != plan.InProgress || got.AssigneeID == nil || *got.AssigneeID != w.other {
		t.Errorf("seeding changed an edited task: %+v", got)
	}
	if n := w.f.AuditCount(t, "onb.plan.seed"); n != 2 {
		t.Errorf("seed audit rows = %d", n)
	}
}

func TestADependentTaskCannotStartOrFinishUntilItsPrerequisiteIsDone(t *testing.T) {
	w := setup(t)
	imp := w.task(t, "students", "Import students")
	if imp.WaitingFor == nil || !strings.Contains(*imp.WaitingFor, "Academic structure") {
		t.Fatalf("waitingFor = %v", imp.WaitingFor)
	}
	for _, st := range []string{plan.InProgress, plan.Done} {
		_, err := w.set(t, imp.ID, st)
		var b plan.Blocked
		if !errors.As(err, &b) {
			t.Fatalf("%s while the prerequisite is open: %v", st, err)
		}
	}
	// the plan says the same in words
	p, _ := w.svc.Plan(w.ctx)
	var students string
	for _, d := range p.Domains {
		if d.ID == "students" && d.BlockerText != nil {
			students = *d.BlockerText
		}
	}
	if students != "Students and guardians waiting for Academic structure" {
		t.Errorf("blocker text = %q", students)
	}
	// finishing the prerequisite (the last academic task) releases it
	for _, x := range []string{"academic year", "classes", "subjects"} {
		if _, err := w.set(t, w.task(t, "academic", x).ID, plan.Done); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := w.set(t, imp.ID, plan.Done); err != nil || got.CompletedAt == nil || got.WaitingFor != nil {
		t.Fatalf("after the prerequisite: %+v %v", got, err)
	}
}

func TestPercentAndStatusAreCountedFromTasks(t *testing.T) {
	w := setup(t)
	p, _ := w.svc.Plan(w.ctx)
	if !p.Seeded || p.Percent != 0 || p.Domains[0].Status != "not_started" {
		t.Fatalf("fresh plan = %+v", p)
	}
	w.set(t, w.task(t, "academic", "academic year").ID, plan.Done)
	w.set(t, w.task(t, "academic", "classes").ID, plan.InProgress)
	p, _ = w.svc.Plan(w.ctx)
	if a := p.Domains[0]; a.ID != "academic" || a.Done != 1 || a.Tasks != 3 || a.Percent != 33 || a.Status != "in_progress" || p.Percent != 20 {
		t.Errorf("academic = %+v, plan percent %d", a, p.Percent)
	}
	for _, x := range []string{"classes", "subjects"} {
		w.set(t, w.task(t, "academic", x).ID, plan.Done)
	}
	if p, _ = w.svc.Plan(w.ctx); p.Domains[0].Status != "needs_review" || p.Domains[0].Percent != 100 {
		t.Errorf("all done = %+v", p.Domains[0])
	}
}

func TestACallerLimitedToOwnRecordsSeesAndUpdatesOnlyTheirTasks(t *testing.T) {
	w := setup(t)
	mine, other := w.task(t, "academic", "academic year"), w.task(t, "academic", "classes")
	w.svc.Update(w.ctx, w.f.Actor, mine.ID, plan.Update{Status: plan.Todo, AssigneeID: &w.f.Actor.UserID})
	w.svc.Update(w.ctx, w.f.Actor, other.ID, plan.Update{Status: plan.Todo, AssigneeID: &w.other})

	own := scope.WithOwnRecords(w.ctx, w.f.Actor.UserID)
	ts, _ := w.svc.List(own, plan.Filter{})
	if len(ts) != 1 || ts[0].ID != mine.ID {
		t.Fatalf("own list = %+v", ts)
	}
	if _, err := w.svc.Get(own, other.ID); !errors.Is(err, plan.ErrNotFound) {
		t.Errorf("someone else's task = %v", err)
	}
	if _, err := w.svc.Update(own, w.f.Actor, other.ID, plan.Update{Status: plan.Done}); !errors.Is(err, plan.ErrNotFound) {
		t.Errorf("update of someone else's task = %v", err)
	}
	if got, err := w.svc.Update(own, w.f.Actor, mine.ID, plan.Update{Status: plan.InProgress, AssigneeID: &w.f.Actor.UserID}); err != nil || got.Status != plan.InProgress {
		t.Errorf("own status change = %+v %v", got, err)
	}
	if _, err := w.svc.Update(own, w.f.Actor, mine.ID, plan.Update{Status: plan.Done, AssigneeID: &w.other}); !errors.Is(err, plan.ErrForbidden) {
		t.Errorf("handing a task on = %v", err)
	}
	due := "2027-01-01"
	if _, err := w.svc.Update(own, w.f.Actor, mine.ID, plan.Update{Status: plan.Done, AssigneeID: &w.f.Actor.UserID, DueDate: &due}); !errors.Is(err, plan.ErrForbidden) {
		t.Errorf("moving the due date = %v", err)
	}
	// "mine" without any scope limit gives the same list
	if ts, _ := w.svc.List(w.ctx, plan.Filter{Mine: true, Who: w.other}); len(ts) != 1 || ts[0].ID != other.ID {
		t.Errorf("mine = %+v", ts)
	}
}

func TestAnotherInstituteSeesNothing(t *testing.T) {
	w := setup(t)
	bravo := modtest.In(w.f.Bravo)
	if ts, _ := w.svc.List(bravo, plan.Filter{}); len(ts) != 0 {
		t.Errorf("bravo tasks = %d", len(ts))
	}
	if p, _ := w.svc.Plan(bravo); p.Seeded {
		t.Error("bravo plan is seeded")
	}
	id := w.task(t, "academic", "classes").ID
	if _, err := w.svc.Get(bravo, id); !errors.Is(err, plan.ErrNotFound) {
		t.Errorf("alpha task from bravo = %v", err)
	}
	if _, err := w.svc.Update(bravo, w.f.Actor, id, plan.Update{Status: plan.Done}); !errors.Is(err, plan.ErrNotFound) {
		t.Errorf("update from bravo = %v", err)
	}
	// an assignee from another institute is refused
	var foreign string
	w.f.Admin.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'zed', 'Zed', 'active') RETURNING id::text`, w.f.Bravo.ID).Scan(&foreign)
	if _, err := w.svc.Update(w.ctx, w.f.Actor, id, plan.Update{Status: plan.Todo, AssigneeID: &foreign}); err == nil {
		t.Error("assigned to a user of another institute")
	}
}
