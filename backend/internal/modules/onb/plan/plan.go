// Package plan implements ONB-03: the onboarding plan's tasks. The domains and their order come from the control tower
// (ONB-01, package controltower); this package adds the tasks inside each domain, who they are assigned to, when they
// are due, and which task must be done first. Percent complete is counted from the tasks, never stored.
package plan

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/onb/controltower"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Task statuses.
const (
	Todo       = "todo"
	InProgress = "in_progress"
	Done       = "done"
)

// ErrNotFound: no such task, or it is assigned to someone else and the caller may only see their own.
var ErrNotFound = resource.ErrNotFound

// ErrForbidden: a caller limited to their own tasks tried to change the assignee or due date.
var ErrForbidden = errorString("plan: not allowed to change the assignee or due date")

// Blocked is returned when the prerequisite task is not done.
type Blocked struct{ Reason string }

func (b Blocked) Error() string { return "plan: " + b.Reason }

type errorString string

func (e errorString) Error() string { return string(e) }

// Task is one onboarding task.
type Task struct {
	ID, Domain, Title, Status         string
	AssigneeID, AssigneeName, DueDate *string
	BlockerText, DependsOnID          *string
	WaitingFor                        *string
	Overdue                           bool
	CompletedAt                       *time.Time
}

// DomainPlan is one domain with the progress of its tasks.
type DomainPlan struct {
	ID, Title, Status string
	OwnerID, DueDate  *string
	Tasks, Done       int
	Percent           int
	WaitingFor        []controltower.Blocker
	BlockerText       *string
}

// Plan is the whole onboarding plan.
type Plan struct {
	Seeded               bool
	Domains              []DomainPlan
	Total, Done, Percent int
}

// Update is what a person may change on a task. Nil clears the field.
type Update struct {
	Status      string
	AssigneeID  *string
	DueDate     *string
	BlockerText *string
}

// Filter narrows a task list. Mine restricts it to Who's tasks.
type Filter struct {
	Domain, Status, Who string
	Mine                bool
}

// Service reads and changes the plan and its tasks.
type Service struct {
	DB  tenancy.Beginner
	Now func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func percent(done, total int) int {
	if total == 0 {
		return 0
	}
	return done * 100 / total
}

const taskSelect = `SELECT t.id::text, t.domain, t.title, t.status, t.assignee_id::text, u.display_name, t.due_date::text, t.blocker_text,
		t.depends_on_id::text, d.domain, d.title, d.status, t.completed_at
	FROM onboarding_tasks t
	LEFT JOIN users u ON u.tenant_id = t.tenant_id AND u.id = t.assignee_id
	LEFT JOIN onboarding_tasks d ON d.tenant_id = t.tenant_id AND d.id = t.depends_on_id AND d.deleted_at IS NULL
	WHERE t.deleted_at IS NULL`

func (s Service) scanTasks(rows pgx.Rows) ([]Task, error) {
	defer rows.Close()
	out := []Task{}
	today := s.now().UTC().Format("2006-01-02")
	for rows.Next() {
		var t Task
		var depDomain, depTitle, depStatus *string
		if err := rows.Scan(&t.ID, &t.Domain, &t.Title, &t.Status, &t.AssigneeID, &t.AssigneeName, &t.DueDate, &t.BlockerText,
			&t.DependsOnID, &depDomain, &depTitle, &depStatus, &t.CompletedAt); err != nil {
			return nil, err
		}
		t.Overdue = t.Status != Done && t.DueDate != nil && *t.DueDate < today
		if depStatus != nil && *depStatus != Done {
			w := "Waiting for " + domainTitle(*depDomain) + ": " + *depTitle
			t.WaitingFor = &w
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func domainTitle(id string) string {
	if d, ok := controltower.Lookup(id); ok {
		return d.Title
	}
	return id
}

func enabledModules(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT module_code FROM tenant_modules WHERE enabled`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out[m] = true
	}
	return out, rows.Err()
}

// Plan returns the domains of the enabled modules with the progress of their tasks.
func (s Service) Plan(ctx context.Context) (Plan, error) {
	var out Plan
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.plan(ctx, tx)
		return err
	})
	return out, err
}

func (s Service) plan(ctx context.Context, tx pgx.Tx) (Plan, error) {
	enabled, err := enabledModules(ctx, tx)
	if err != nil {
		return Plan{}, err
	}
	type count struct{ total, done, started int }
	counts := map[string]count{}
	rows, err := tx.Query(ctx, `SELECT domain, count(*), count(*) FILTER (WHERE status = 'done'), count(*) FILTER (WHERE status <> 'todo')
		FROM onboarding_tasks WHERE deleted_at IS NULL GROUP BY domain`)
	if err != nil {
		return Plan{}, err
	}
	for rows.Next() {
		var d string
		var c count
		if err := rows.Scan(&d, &c.total, &c.done, &c.started); err != nil {
			rows.Close()
			return Plan{}, err
		}
		counts[d] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Plan{}, err
	}
	type mark struct {
		owner, due *string
		state      string
	}
	marks := map[string]mark{}
	rows, err = tx.Query(ctx, `SELECT domain, owner_id::text, due_date::text, state FROM onboarding_domains WHERE deleted_at IS NULL`)
	if err != nil {
		return Plan{}, err
	}
	for rows.Next() {
		var d string
		var m mark
		if err := rows.Scan(&d, &m.owner, &m.due, &m.state); err != nil {
			rows.Close()
			return Plan{}, err
		}
		marks[d] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Plan{}, err
	}

	out := Plan{Domains: []DomainPlan{}}
	finished := map[string]bool{} // domain has tasks and every one is done
	for _, d := range controltower.Domains {
		if !enabled[d.Module] {
			continue
		}
		c, m := counts[d.ID], marks[d.ID]
		dp := DomainPlan{ID: d.ID, Title: d.Title, Tasks: c.total, Done: c.done, Percent: percent(c.done, c.total), OwnerID: m.owner, DueDate: m.due, WaitingFor: []controltower.Blocker{}}
		switch {
		case c.total > 0 && c.done == c.total && m.state == controltower.StateReady:
			dp.Status = controltower.Ready
		case c.total > 0 && c.done == c.total:
			dp.Status = controltower.NeedsReview
		case c.started > 0:
			dp.Status = controltower.InProgress
		default:
			dp.Status = controltower.NotStarted
		}
		finished[d.ID] = c.total > 0 && c.done == c.total
		var names []string
		for _, n := range d.Needs {
			// a prerequisite with no tasks (or whose module is off) holds nothing up
			if nd, ok := controltower.Lookup(n); ok && enabled[nd.Module] && counts[n].total > 0 && !finished[n] {
				dp.WaitingFor = append(dp.WaitingFor, controltower.Blocker{ID: nd.ID, Title: nd.Title})
				names = append(names, nd.Title)
			}
		}
		if len(names) > 0 {
			b := d.Title + " waiting for " + strings.Join(names, " and ")
			dp.BlockerText = &b
		}
		out.Domains = append(out.Domains, dp)
		out.Total += c.total
		out.Done += c.done
	}
	out.Percent = percent(out.Done, out.Total)
	out.Seeded = out.Total > 0
	return out, nil
}

// List returns the tasks in plan order. A caller limited to their own records only gets theirs.
func (s Service) List(ctx context.Context, f Filter) ([]Task, error) {
	q, args := taskSelect, []any{}
	add := func(cond, v string) {
		args = append(args, v)
		q += " AND " + strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args)))
	}
	if f.Domain != "" {
		add("t.domain = ?", f.Domain)
	}
	if f.Status != "" {
		add("t.status = ?", f.Status)
	}
	if who, ok := scope.OwnRecords(ctx); ok {
		add("t.assignee_id::text = ?", who)
	} else if f.Mine {
		add("t.assignee_id::text = ?", f.Who)
	}
	q += " ORDER BY t.domain, t.sort_order, t.created_at, t.id"
	var out []Task
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		out, err = s.scanTasks(rows)
		return err
	})
	return out, err
}

func (s Service) get(ctx context.Context, tx pgx.Tx, id string, lock bool) (Task, error) {
	if !refs.IsUUID(id) {
		return Task{}, ErrNotFound
	}
	q := taskSelect + ` AND t.id = $1::uuid`
	if lock {
		q += ` FOR UPDATE OF t`
	}
	rows, err := tx.Query(ctx, q, id)
	if err != nil {
		return Task{}, err
	}
	ts, err := s.scanTasks(rows)
	if err != nil {
		return Task{}, err
	}
	if len(ts) == 0 {
		return Task{}, ErrNotFound
	}
	if who, ok := scope.OwnRecords(ctx); ok && (ts[0].AssigneeID == nil || *ts[0].AssigneeID != who) {
		return Task{}, ErrNotFound // do not reveal that someone else's task exists
	}
	return ts[0], nil
}

// Get returns one task.
func (s Service) Get(ctx context.Context, id string) (Task, error) {
	var out Task
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.get(ctx, tx, id, false)
		return err
	})
	return out, err
}

func eq(a, b *string) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

// Update sets a task's status, assignee, due date and blocker note.
//
// Starting or finishing a task whose prerequisite task is not done is refused (Blocked). A caller limited to their own
// records may change only the status and the note of their own task; a different assignee or due date is ErrForbidden.
func (s Service) Update(ctx context.Context, actor audit.Actor, id string, in Update) (Task, error) {
	var out Task
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		var fe crud.FieldErrors
		if in.Status != Todo && in.Status != InProgress && in.Status != Done {
			fe.Add("status", "invalid", "Choose todo, in_progress or done.")
		}
		var due *time.Time
		if in.DueDate != nil {
			t, err := time.Parse("2006-01-02", *in.DueDate)
			if err != nil {
				fe.Add("dueDate", "invalid", "Enter the due date as YYYY-MM-DD.")
			}
			due = &t
		}
		if in.BlockerText != nil {
			t := strings.TrimSpace(*in.BlockerText)
			if t == "" {
				in.BlockerText = nil
			} else if len(t) > 500 {
				fe.Add("blockerText", "too_long", "Use at most 500 characters.")
			} else {
				in.BlockerText = &t
			}
		}
		if in.AssigneeID != nil {
			var ok bool
			if !refs.IsUUID(*in.AssigneeID) {
				fe.Add("assigneeId", "invalid", "Choose an active user of this institute.")
			} else if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND deleted_at IS NULL AND status = 'active')`, *in.AssigneeID).Scan(&ok); err != nil {
				return err
			} else if !ok {
				fe.Add("assigneeId", "not_found", "Choose an active user of this institute.")
			}
		}
		if len(fe) > 0 {
			return fe
		}
		if _, own := scope.OwnRecords(ctx); own && (!eq(in.AssigneeID, cur.AssigneeID) || !eq(in.DueDate, cur.DueDate)) {
			return ErrForbidden
		}
		if in.Status != Todo && in.Status != cur.Status && cur.WaitingFor != nil {
			return Blocked{Reason: *cur.WaitingFor + " is not done yet."}
		}
		if _, err := tx.Exec(ctx, `UPDATE onboarding_tasks SET status = $2, assignee_id = $3::uuid, due_date = $4, blocker_text = $5,
			completed_at = CASE WHEN $2 = 'done' THEN COALESCE(completed_at, now()) ELSE NULL END, updated_by = NULLIF($6, '')::uuid
			WHERE id = $1::uuid`, id, in.Status, in.AssigneeID, due, in.BlockerText, actor.UserID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, actor, audit.Entry{Action: "onb.tasks.update", ResourceType: "onboarding_task", ResourceID: id,
			Before: map[string]any{"status": cur.Status, "assigneeId": cur.AssigneeID, "dueDate": cur.DueDate, "blockerText": cur.BlockerText},
			After:  map[string]any{"status": in.Status, "assigneeId": in.AssigneeID, "dueDate": in.DueDate, "blockerText": in.BlockerText}}); err != nil {
			return err
		}
		if in.AssigneeID != nil && !eq(in.AssigneeID, cur.AssigneeID) && *in.AssigneeID != actor.UserID {
			if err := notify.Notify(ctx, tx, []string{*in.AssigneeID}, notify.Notification{Kind: "onboarding.task_assigned",
				Title: "Onboarding task assigned to you", Body: cur.Title, Link: "/onboarding"}); err != nil {
				return err
			}
		}
		out, err = s.get(ctx, tx, id, false)
		return err
	})
	return out, err
}
