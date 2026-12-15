package apiv1_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type planBody struct {
	Seeded  bool `json:"seeded"`
	Total   int  `json:"total"`
	Domains []struct {
		ID, Status  string
		BlockerText *string
	} `json:"domains"`
}

type taskBody struct {
	ID         string  `json:"id"`
	Domain     string  `json:"domain"`
	Title      string  `json:"title"`
	Status     string  `json:"status"`
	AssigneeID *string `json:"assigneeId"`
	WaitingFor *string `json:"waitingFor"`
}

// helperUser adds a user whose onb.tasks grant covers their own records only ("self") and returns its id.
func (s accessStack) helperUser(t *testing.T) string {
	t.Helper()
	hash, _ := identity.HashPassword(password)
	var uid, rid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'helper', 'helper', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'helper', 'helper') RETURNING id::text`, s.tenantID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"onb.tasks.view", "onb.tasks.edit", "onb.tasks.create"} {
		if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, $3, 'self')`, s.tenantID, rid, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
		t.Fatal(err)
	}
	return uid
}

func TestOnboardingPlanAccessMatrix(t *testing.T) {
	s := newAccessStack(t)
	admin := s.signIn(t, "boss").AccessToken
	principal, clerk := s.signIn(t, "pria").AccessToken, s.signIn(t, "clerk").AccessToken
	teacher, nobody := s.signIn(t, "tina").AccessToken, s.signIn(t, "nobody").AccessToken

	// before seeding: an empty plan, not an error
	if got := decode[planBody](t, s.get("/onboarding/plan", admin)); got.Seeded {
		t.Errorf("fresh plan seeded = %+v", got)
	}
	rec := s.send(http.MethodPost, "/onboarding/plan/seed", admin, ``)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed = %d %s", rec.Code, rec.Body)
	}
	if got := decode[planBody](t, rec); !got.Seeded || got.Domains[0].ID != "academic" {
		t.Errorf("seeded plan = %+v", got)
	}

	// granted: Admin, Principal (template grant) and the registrar (tenant-wide data-owner grant) read the plan and tasks
	for name, tok := range map[string]string{"admin": admin, "principal": principal, "registrar": clerk} {
		for _, path := range []string{"/onboarding/plan", "/onboarding/tasks", "/onboarding/tasks?mine=true"} {
			if rec := s.get(path, tok); rec.Code != http.StatusOK {
				t.Errorf("%s GET %s = %d %s", name, path, rec.Code, rec.Body)
			}
		}
	}
	if rec := s.send(http.MethodPost, "/onboarding/plan/seed", principal, ``); rec.Code != http.StatusOK {
		t.Errorf("principal seed = %d", rec.Code)
	}

	// denied: no onb.tasks grant at all, and no sign-in
	tasks := decode[struct{ Items []taskBody }](t, s.get("/onboarding/tasks", admin)).Items
	if len(tasks) == 0 {
		t.Fatal("no tasks seeded")
	}
	one := "/onboarding/tasks/" + tasks[0].ID
	for name, tok := range map[string]string{"teacher": teacher, "no role": nobody} {
		for _, c := range []struct{ method, path, body string }{
			{http.MethodGet, "/onboarding/plan", ""}, {http.MethodPost, "/onboarding/plan/seed", ""}, {http.MethodGet, "/onboarding/tasks", ""},
			{http.MethodGet, one, ""}, {http.MethodPut, one, `{"status":"done"}`},
		} {
			if rec := s.send(c.method, c.path, tok, c.body); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d", name, c.method, c.path, rec.Code)
			}
		}
	}
	if rec := s.get("/onboarding/tasks", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", rec.Code)
	}

	// wrong scope: a grant for own records only reaches only the tasks assigned to that user, and never the plan or seeding
	uid := s.helperUser(t)
	helper := s.signIn(t, "helper").AccessToken
	if rec := s.send(http.MethodPut, "/onboarding/tasks/"+tasks[0].ID, admin, `{"status":"todo","assigneeId":"`+uid+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("assign = %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct{ method, path string }{{http.MethodGet, "/onboarding/plan"}, {http.MethodPost, "/onboarding/plan/seed"}} {
		if rec := s.send(c.method, c.path, helper, ``); rec.Code != http.StatusForbidden {
			t.Errorf("own-records %s %s = %d", c.method, c.path, rec.Code)
		}
	}
	if got := decode[struct{ Items []taskBody }](t, s.get("/onboarding/tasks", helper)).Items; len(got) != 1 || got[0].ID != tasks[0].ID {
		t.Errorf("own-records list = %+v", got)
	}
	if rec := s.get("/onboarding/tasks/"+tasks[1].ID, helper); rec.Code != http.StatusNotFound {
		t.Errorf("someone else's task = %d", rec.Code)
	}
	if rec := s.send(http.MethodPut, "/onboarding/tasks/"+tasks[1].ID, helper, `{"status":"done"}`); rec.Code != http.StatusNotFound {
		t.Errorf("update of someone else's task = %d", rec.Code)
	}
	if rec := s.send(http.MethodPut, one, helper, `{"status":"in_progress","assigneeId":"`+uid+`"}`); rec.Code != http.StatusOK {
		t.Errorf("own status change = %d %s", rec.Code, rec.Body)
	}
	if rec := s.send(http.MethodPut, one, helper, `{"status":"in_progress"}`); rec.Code != http.StatusForbidden {
		t.Errorf("dropping the assignee = %d", rec.Code)
	}
}

func TestOnboardingTaskUpdateRules(t *testing.T) {
	s := newAccessStack(t)
	admin := s.signIn(t, "boss").AccessToken
	s.send(http.MethodPost, "/onboarding/plan/seed", admin, ``)
	var students taskBody
	for _, x := range decode[struct{ Items []taskBody }](t, s.get("/onboarding/tasks?domain=students", admin)).Items {
		if strings.HasPrefix(x.Title, "Import students") {
			students = x
		}
	}
	if students.WaitingFor == nil {
		t.Fatalf("students task = %+v", students)
	}
	rec := s.send(http.MethodPut, "/onboarding/tasks/"+students.ID, admin, `{"status":"in_progress"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Academic structure") {
		t.Errorf("start while waiting = %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{"status":"later"}`, `{"status":"todo","dueDate":"31/12/2026"}`, `{"status":"todo","assigneeId":"00000000-0000-0000-0000-000000000001"}`} {
		if rec := s.send(http.MethodPut, "/onboarding/tasks/"+students.ID, admin, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := s.send(http.MethodPut, "/onboarding/tasks/00000000-0000-0000-0000-000000000001", admin, `{"status":"todo"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown task = %d", rec.Code)
	}
}

func TestOnboardingPlanIsGoneWhenTheModuleIsOff(t *testing.T) {
	s := newAccessStack(t)
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'onb'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	admin := s.signIn(t, "boss").AccessToken
	for _, c := range []struct{ method, path string }{{http.MethodGet, "/onboarding/plan"}, {http.MethodPost, "/onboarding/plan/seed"}, {http.MethodGet, "/onboarding/tasks"}} {
		if rec := s.send(c.method, c.path, admin, ``); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s with the module off = %d", c.method, c.path, rec.Code)
		}
	}
}
