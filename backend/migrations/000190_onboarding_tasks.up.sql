-- Onboarding tasks (ONB-03). PROVISIONAL number: renumber at merge with ops/migration-renumber.sh (decision 0033).
--
-- A task belongs to the institute's onboarding plan (onboarding_plans, ONB-01) and to one onboarding domain. It can be
-- assigned to a user, have a due date, and wait on another task (depends_on_id): it cannot be started or finished until
-- that task is done (enforced by the service). template_key marks tasks created from the built-in template so seeding
-- twice adds nothing. Percent complete is never stored; it is counted from the tasks.
--
-- The Principal gets the whole onb.tasks resource (the Admin has it through *.*.*; the data-owner roles already hold it).

INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('principal', 'onb.tasks.*', 'tenant')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, tp.permission_code, tp.scope
FROM roles r
JOIN role_template_permissions tp ON tp.template_code = 'principal' AND tp.permission_code = 'onb.tasks.*'
WHERE r.template_code = 'principal' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;

CREATE TABLE onboarding_tasks (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    plan_id       uuid NOT NULL,
    domain        text NOT NULL CHECK (domain IN ('academic', 'students', 'staff', 'fees', 'library', 'transport', 'residential',
                                                  'cafeteria', 'inventory', 'health', 'devices', 'communication', 'certificates')),
    template_key  text,
    title         text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    sort_order    integer NOT NULL DEFAULT 0,
    status        text NOT NULL DEFAULT 'todo' CHECK (status IN ('todo', 'in_progress', 'done')),
    assignee_id   uuid,
    due_date      date,
    blocker_text  text CHECK (blocker_text IS NULL OR length(blocker_text) <= 500),
    depends_on_id uuid,
    completed_at  timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    FOREIGN KEY (tenant_id, plan_id)       REFERENCES onboarding_plans (tenant_id, id),
    FOREIGN KEY (tenant_id, assignee_id)   REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, depends_on_id) REFERENCES onboarding_tasks (tenant_id, id),
    CHECK (depends_on_id IS NULL OR depends_on_id <> id),
    CHECK ((status = 'done') = (completed_at IS NOT NULL)),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE onboarding_tasks IS 'Tasks of the institute onboarding plan (ONB-03): assignee, due date, status and an optional prerequisite task. Percent complete is counted, never stored.';
CREATE UNIQUE INDEX onboarding_tasks_template_uq ON onboarding_tasks (tenant_id, plan_id, template_key) WHERE template_key IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX onboarding_tasks_assignee_idx ON onboarding_tasks (tenant_id, assignee_id) WHERE assignee_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX onboarding_tasks_domain_idx ON onboarding_tasks (tenant_id, domain, sort_order) WHERE deleted_at IS NULL;
CREATE TRIGGER onboarding_tasks_updated_at BEFORE UPDATE ON onboarding_tasks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE onboarding_tasks ENABLE ROW LEVEL SECURITY;
CREATE POLICY onboarding_tasks_tenant ON onboarding_tasks USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
