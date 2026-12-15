-- 000140_teachers (ACA-23). PROVISIONAL number: renumber at merge with ops/migration-renumber.sh (decision 0033).
-- A teacher is a user of the institute (users, person_type staff) plus the teaching record below; there is no second
-- person table. Name, login and status stay on users; personal phone and email stay on staff_profiles (STF-02) and are
-- served only through GET /teachers/{id}/contact, which needs the sensitive permission added here and is audited.

CREATE TABLE teachers (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id       uuid NOT NULL,
    code          text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    employee_code text CHECK (length(btrim(employee_code)) BETWEEN 1 AND 40),
    department    text CHECK (length(btrim(department)) BETWEEN 1 AND 100),
    qualification text CHECK (length(btrim(qualification)) BETWEEN 1 AND 200),
    status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE teachers IS 'Teaching record of a staff user (ACA-23). department is a label until HR departments exist (HRP); qualification is a short summary, not documents.';
CREATE UNIQUE INDEX teachers_tenant_code_uq ON teachers (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX teachers_tenant_user_uq ON teachers (tenant_id, user_id) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX teachers_tenant_employee_uq ON teachers (tenant_id, lower(employee_code)) WHERE deleted_at IS NULL AND employee_code IS NOT NULL;
CREATE TRIGGER teachers_updated_at BEFORE UPDATE ON teachers FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE teachers ENABLE ROW LEVEL SECURITY;
CREATE POLICY teachers_tenant ON teachers USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Staff contact details. Kept in hrp so the teacher and registrar templates (aca.*.view) do not reach it by wildcard;
-- Admin (*.*.*), HR manager (hrp.*.*) and Principal (hrp.*.view) hold it by default.
INSERT INTO permissions (code, module, resource, action, sensitive)
VALUES ('hrp.staff_contacts.view', 'hrp', 'staff_contacts', 'view', true)
ON CONFLICT (code) DO NOTHING;
