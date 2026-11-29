-- Student concessions (FEE-03): a concession type given to one student on some fee types, with its value (paise when
-- the type is fixed, basis points when a percentage) and the dates it applies between. Permissions
-- fee.student_concessions.* exist (000007). Concessions say something about a family's money: tenant-wide grants only.
CREATE TABLE student_concessions (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    student_id         uuid NOT NULL,
    concession_type_id uuid NOT NULL,
    value              bigint NOT NULL CHECK (value > 0),
    effective_from     date NOT NULL,
    effective_until    date,
    note               text CHECK (note IS NULL OR length(note) <= 500),
    status             text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    created_by         uuid,
    updated_by         uuid,
    deleted_at         timestamptz,
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, concession_type_id) REFERENCES concession_types (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT student_concessions_dates_ck CHECK (effective_until IS NULL OR effective_until >= effective_from)
);
COMMENT ON TABLE student_concessions IS 'A concession given to a student on some fee types between two dates (FEE-03).';
CREATE INDEX student_concessions_student_idx ON student_concessions (tenant_id, student_id) WHERE deleted_at IS NULL;
-- a concession saved without a value takes its type's default
CREATE FUNCTION student_concessions_default_value() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.value IS NULL THEN
        SELECT default_value INTO NEW.value FROM concession_types WHERE tenant_id = NEW.tenant_id AND id = NEW.concession_type_id;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER student_concessions_default_value BEFORE INSERT OR UPDATE ON student_concessions FOR EACH ROW EXECUTE FUNCTION student_concessions_default_value();
CREATE TRIGGER student_concessions_updated_at BEFORE UPDATE ON student_concessions FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE student_concessions ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_concessions_tenant ON student_concessions USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE student_concession_fee_types (
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    concession_id uuid NOT NULL,
    fee_type_id   uuid NOT NULL,
    PRIMARY KEY (tenant_id, concession_id, fee_type_id),
    FOREIGN KEY (tenant_id, concession_id) REFERENCES student_concessions (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, fee_type_id) REFERENCES fee_types (tenant_id, id)
);
CREATE INDEX student_concession_fee_types_type_idx ON student_concession_fee_types (tenant_id, fee_type_id);
ALTER TABLE student_concession_fee_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_concession_fee_types_tenant ON student_concession_fee_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
