-- Lesson plans (ACA-28): a teacher's plan for teaching one subject to one class section. PROVISIONAL number; renumber at
-- merge with ops/migration-renumber.sh (decision 0033). Rules kept in the service (CTO defaults, see the PR): a teacher
-- reads the published plans of their class sections and their own plans (drafts included); only the author changes or
-- deletes a plan; the Admin and the Principal (tenant-wide aca.lesson_plans.*) read and write everything.
-- No attachments yet: the files module has no purpose for them. The permissions aca.lesson_plans.* exist (000007).

CREATE TABLE lesson_plans (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    class_section_id uuid NOT NULL,
    subject_id       uuid NOT NULL,
    title            text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
    objectives       text CHECK (objectives IS NULL OR length(objectives) <= 2000),
    content          text CHECK (content IS NULL OR length(content) <= 10000),
    plan_date        date,
    period           smallint CHECK (period IS NULL OR period BETWEEN 1 AND 12),
    status           text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published')),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, class_section_id) REFERENCES class_section_mappings (tenant_id, id),
    FOREIGN KEY (tenant_id, subject_id)       REFERENCES subjects (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE lesson_plans IS 'Lesson plan of a class section and subject (ACA-28). draft is visible to its author and school-wide readers only.';
CREATE INDEX lesson_plans_section_idx ON lesson_plans (tenant_id, class_section_id, plan_date) WHERE deleted_at IS NULL;
CREATE INDEX lesson_plans_author_idx ON lesson_plans (tenant_id, created_by) WHERE deleted_at IS NULL;
CREATE TRIGGER lesson_plans_updated_at BEFORE UPDATE ON lesson_plans FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE lesson_plans ENABLE ROW LEVEL SECURITY;
CREATE POLICY lesson_plans_tenant ON lesson_plans USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Teachers hold the four permissions for their class sections (templates, and unedited teacher roles as 000108 does).
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('teacher', 'aca.lesson_plans.view',   'class_section'),
    ('teacher', 'aca.lesson_plans.create', 'class_section'),
    ('teacher', 'aca.lesson_plans.edit',   'class_section'),
    ('teacher', 'aca.lesson_plans.delete', 'class_section')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, p.code, 'class_section'
FROM roles r
CROSS JOIN unnest(ARRAY['aca.lesson_plans.view', 'aca.lesson_plans.create', 'aca.lesson_plans.edit', 'aca.lesson_plans.delete']) AS p(code)
WHERE r.template_code = 'teacher' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
