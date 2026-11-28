-- Attendance registers (ATT-09): one register per class section per day, the sheet on which attendance is taken
-- (ATT-01 will fill it). Registers are numbered by the database, ATR-000001 per institute, with the same counter
-- pattern as enquiries (000031): the number is taken inside the creating transaction and never reused.
-- Permissions att.attendance_registers.* already exist (000007).

CREATE TABLE attendance_register_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value bigint NOT NULL CHECK (last_value > 0)
);
COMMENT ON TABLE attendance_register_counters IS 'Last automatic register number given in each institute. Written only by attendance_registers_assign_code().';
ALTER TABLE attendance_register_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY attendance_register_counters_tenant ON attendance_register_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE attendance_registers (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code            text NOT NULL,
    year_id         uuid NOT NULL,
    class_id        uuid NOT NULL,
    section_id      uuid NOT NULL,
    attendance_date date NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    created_by      uuid,
    updated_by      uuid,
    deleted_at      timestamptz,
    FOREIGN KEY (tenant_id, year_id)    REFERENCES academic_years (tenant_id, id),
    FOREIGN KEY (tenant_id, class_id)   REFERENCES classes (tenant_id, id),
    FOREIGN KEY (tenant_id, section_id) REFERENCES sections (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE attendance_registers IS 'The attendance sheet of one class section on one day (ATT-09). Numbered ATR-000001 by the database.';
CREATE UNIQUE INDEX attendance_registers_code_uq ON attendance_registers (tenant_id, lower(code));
CREATE UNIQUE INDEX attendance_registers_day_uq ON attendance_registers (tenant_id, year_id, class_id, section_id, attendance_date) WHERE deleted_at IS NULL;
CREATE INDEX attendance_registers_date_idx ON attendance_registers (tenant_id, attendance_date DESC) WHERE deleted_at IS NULL;

CREATE FUNCTION attendance_registers_assign_code() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
BEGIN
    -- the upsert takes a row lock held until the creating transaction ends: concurrent creates take turns
    INSERT INTO attendance_register_counters (tenant_id, last_value) VALUES (NEW.tenant_id, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = attendance_register_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.code := 'ATR-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER attendance_registers_assign_code BEFORE INSERT ON attendance_registers FOR EACH ROW EXECUTE FUNCTION attendance_registers_assign_code();
CREATE TRIGGER attendance_registers_updated_at BEFORE UPDATE ON attendance_registers FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE attendance_registers ENABLE ROW LEVEL SECURITY;
CREATE POLICY attendance_registers_tenant ON attendance_registers USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
