package plan

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/onb/controltower"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

type tmplTask struct{ Key, Title string }

// Template is the default task list per onboarding domain, in the order the tasks are done. It names what a school
// has to load, not how well: no deadline, owner or quantity is guessed here (open questions are in APPROVALS.md).
// The first task of a domain waits for the last task of the domain it depends on (the control tower's graph).
var Template = map[string][]tmplTask{
	"academic":      {{"years", "Create the academic year and its terms"}, {"classes", "Add classes and sections"}, {"subjects", "Add subjects and map them to classes"}},
	"students":      {{"students", "Import students"}, {"guardians", "Import guardians and link them to students"}},
	"staff":         {{"staff", "Import staff records"}},
	"fees":          {{"structures", "Set up fee categories and fee structures"}},
	"library":       {{"catalogue", "Load the book catalogue"}},
	"transport":     {{"routes", "Add routes, stops and vehicles"}},
	"residential":   {{"hostels", "Add hostels and rooms"}},
	"cafeteria":     {{"menu", "Set up the menu and items"}},
	"inventory":     {{"items", "Load stock items"}},
	"health":        {{"profiles", "Load student health profiles"}},
	"devices":       {{"devices", "Register devices and cards"}},
	"communication": {{"templates", "Set up message templates"}},
	"certificates":  {{"templates", "Set up certificate templates"}},
}

// Seed creates the template tasks of every enabled module that do not exist yet. Running it twice adds nothing, and it
// never touches a task that is already there.
func (s Service) Seed(ctx context.Context, actor audit.Actor) (Plan, error) {
	var out Plan
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		enabled, err := enabledModules(ctx, tx)
		if err != nil {
			return err
		}
		// the same lock the control tower takes, so a plan is never created twice
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('onb_tower:' || current_setting('app.tenant_id')))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO onboarding_plans (tenant_id, created_by) SELECT app_current_tenant(), NULLIF($1, '')::uuid
			WHERE NOT EXISTS (SELECT 1 FROM onboarding_plans WHERE deleted_at IS NULL)`, actor.UserID); err != nil {
			return err
		}
		last := map[string]string{} // domain -> id of its last task
		created := 0
		for _, d := range controltower.Domains { // dependency order: prerequisites are seeded first
			if !enabled[d.Module] {
				continue
			}
			var prev *string
			for i := len(d.Needs) - 1; i >= 0 && prev == nil; i-- {
				if id, ok := last[d.Needs[i]]; ok {
					prev = &id
				}
			}
			for i, t := range Template[d.ID] {
				key := d.ID + "." + t.Key
				var id string
				var dep *string
				if i == 0 {
					dep = prev
				}
				err := tx.QueryRow(ctx, `INSERT INTO onboarding_tasks (tenant_id, plan_id, domain, template_key, title, sort_order, depends_on_id, created_by)
					SELECT app_current_tenant(), p.id, $1, $2, $3, $4, $5::uuid, NULLIF($6, '')::uuid FROM onboarding_plans p WHERE p.deleted_at IS NULL
					ON CONFLICT (tenant_id, plan_id, template_key) WHERE template_key IS NOT NULL AND deleted_at IS NULL DO NOTHING RETURNING id::text`,
					d.ID, key, t.Title, i, dep, actor.UserID).Scan(&id)
				switch {
				case err == pgx.ErrNoRows:
					if err := tx.QueryRow(ctx, `SELECT id::text FROM onboarding_tasks WHERE template_key = $1 AND deleted_at IS NULL`, key).Scan(&id); err != nil {
						return err
					}
				case err != nil:
					return err
				default:
					created++
				}
				last[d.ID] = id
			}
		}
		if err := audit.Record(ctx, tx, actor, audit.Entry{Action: "onb.plan.seed", ResourceType: "onboarding_plan", ResourceID: "plan",
			After: map[string]any{"tasksCreated": created}}); err != nil {
			return err
		}
		out, err = s.plan(ctx, tx)
		return err
	})
	return out, err
}
