-- 000102_student_conduct: merit and misconduct records on a student (STU-06). Personal data about a child: reads are
-- audited and the API serves it to tenant-wide grants only. The permissions are already in the catalog (000007).
CREATE TABLE student_conduct_records (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    student_id      uuid NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('merit', 'misconduct')),
    category        text CHECK (category IS NULL OR length(category) <= 100),
    severity        text NOT NULL CHECK (severity IN ('minor', 'moderate', 'major')),
    happened_on     date NOT NULL,
    description     text CHECK (description IS NULL OR length(description) <= 2000),
    action_taken    text CHECK (action_taken IS NULL OR length(action_taken) <= 1000),
    family_informed boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    created_by      uuid,
    updated_by      uuid,
    deleted_at      timestamptz,
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE student_conduct_records IS 'A merit or misconduct record on a student (STU-06). Personal data: reads are audited; tenant-wide grants only.';
CREATE INDEX student_conduct_student_idx ON student_conduct_records (tenant_id, student_id, happened_on DESC) WHERE deleted_at IS NULL;
CREATE TRIGGER student_conduct_records_updated_at BEFORE UPDATE ON student_conduct_records FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE student_conduct_records ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_conduct_records_tenant ON student_conduct_records USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
