-- Duty assignments (ACA-19): one staff member on one duty on one day, with an optional time, remarks and a status the
-- school sets by hand (scheduled, done, missed, cancelled). The person is a staff user of the same institute; the
-- record holds no personal data beyond that link (the API shows the user's display name). Assignments are entered
-- by hand: they are not generated from rosters (ACA-09). Permissions aca.duty_assignments.* already exist (000007);
-- the default grants come from the aca.* wildcards of 000006.

CREATE TABLE duty_assignments (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    duty_date     date NOT NULL,
    duty_type_id  uuid NOT NULL,
    staff_user_id uuid NOT NULL,
    start_time    text CHECK (start_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    end_time      text CHECK (end_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    remarks       text CHECK (remarks IS NULL OR length(remarks) <= 500),
    status        text NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled', 'done', 'missed', 'cancelled')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, duty_type_id) REFERENCES duty_types (tenant_id, id),
    FOREIGN KEY (tenant_id, staff_user_id) REFERENCES users (tenant_id, id),
    CONSTRAINT duty_assignments_times_ck CHECK ((start_time IS NULL) = (end_time IS NULL) AND (start_time IS NULL OR end_time > start_time))
);
COMMENT ON TABLE duty_assignments IS 'A staff member on a duty on one day (ACA-19).';
CREATE INDEX duty_assignments_tenant_date_idx ON duty_assignments (tenant_id, duty_date) WHERE deleted_at IS NULL;
CREATE INDEX duty_assignments_tenant_staff_idx ON duty_assignments (tenant_id, staff_user_id, duty_date) WHERE deleted_at IS NULL;
CREATE INDEX duty_assignments_tenant_type_idx ON duty_assignments (tenant_id, duty_type_id) WHERE deleted_at IS NULL;
CREATE TRIGGER duty_assignments_updated_at BEFORE UPDATE ON duty_assignments FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE duty_assignments ENABLE ROW LEVEL SECURITY;
CREATE POLICY duty_assignments_tenant ON duty_assignments USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
