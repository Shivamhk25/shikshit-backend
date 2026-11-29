-- Student fee elections (FEE-05): a student opting in to an "optional" fee type (transport, a club, hostel meals) for
-- one academic year. Fee collection (FEE-01) bills an optional fee type only to students with an active election for
-- the schedule's year. Permissions fee.student_fee_elections.* exist (000007).
CREATE TABLE student_fee_elections (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    student_id  uuid NOT NULL,
    fee_type_id uuid NOT NULL,
    year_id     uuid NOT NULL,
    elected_on  date NOT NULL,
    note        text CHECK (note IS NULL OR length(note) <= 500),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    FOREIGN KEY (tenant_id, student_id)  REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, fee_type_id) REFERENCES fee_types (tenant_id, id),
    FOREIGN KEY (tenant_id, year_id)     REFERENCES academic_years (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE student_fee_elections IS 'A student opting in to an optional fee type for an academic year (FEE-05).';
CREATE UNIQUE INDEX student_fee_elections_once_uq ON student_fee_elections (tenant_id, student_id, fee_type_id, year_id) WHERE deleted_at IS NULL;
CREATE INDEX student_fee_elections_type_idx ON student_fee_elections (tenant_id, fee_type_id, year_id) WHERE deleted_at IS NULL;
CREATE TRIGGER student_fee_elections_updated_at BEFORE UPDATE ON student_fee_elections FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE student_fee_elections ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_fee_elections_tenant ON student_fee_elections USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
