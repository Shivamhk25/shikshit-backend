-- Online registrations (ADM-01): applications a family sent in through the school's website or app. Staff list them and
-- move them along; turning one into a student registration (ADM-06) or a student is a later step. Personal data of a
-- child and a parent: reads are audited. A row exists only if the guardian gave consent (consent_given, consent_at).
-- Aadhaar, religion, caste, category and income are not stored (decision 0009). The public submit endpoint is not built
-- yet (rate limit and host-based tenant lookup need approval); rows are written by the service only.

CREATE TABLE online_registration_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value integer NOT NULL DEFAULT 0 CHECK (last_value >= 0)
);
ALTER TABLE online_registration_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY online_registration_counters_tenant ON online_registration_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE FUNCTION next_online_registration_reference(p_tenant uuid) RETURNS text LANGUAGE sql AS $$
    INSERT INTO online_registration_counters (tenant_id, last_value) VALUES (p_tenant, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = online_registration_counters.last_value + 1
    RETURNING 'OLR-' || lpad(last_value::text, 6, '0')
$$;

CREATE TABLE online_registrations (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    reference      text NOT NULL,
    first_name     text NOT NULL CHECK (length(btrim(first_name)) BETWEEN 1 AND 100),
    last_name      text CHECK (last_name IS NULL OR length(last_name) <= 100),
    date_of_birth  date NOT NULL,
    gender         text CHECK (gender IS NULL OR gender IN ('male', 'female', 'other')),
    guardian_name  text NOT NULL CHECK (length(btrim(guardian_name)) BETWEEN 1 AND 150),
    guardian_phone text NOT NULL CHECK (guardian_phone ~ '^[0-9+() -]{7,20}$'),
    class_id       uuid NOT NULL,
    year_id        uuid NOT NULL,
    status         text NOT NULL DEFAULT 'submitted' CHECK (status IN ('submitted', 'under_review', 'accepted', 'rejected', 'withdrawn')),
    consent_given  boolean NOT NULL CHECK (consent_given),
    consent_at     timestamptz NOT NULL,
    submitted_at   timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    created_by     uuid,
    updated_by     uuid,
    deleted_at     timestamptz,
    FOREIGN KEY (tenant_id, class_id) REFERENCES classes (tenant_id, id),
    FOREIGN KEY (tenant_id, year_id)  REFERENCES academic_years (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE online_registrations IS 'An application a family sent in online (ADM-01). Personal data of a child and a parent: reads are audited. The reference is given by a trigger and never changes.';
CREATE UNIQUE INDEX online_registrations_reference_uq ON online_registrations (tenant_id, reference);
CREATE INDEX online_registrations_status_idx ON online_registrations (tenant_id, status, submitted_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX online_registrations_class_idx ON online_registrations (tenant_id, class_id, year_id) WHERE deleted_at IS NULL;

CREATE FUNCTION online_registrations_before_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.reference := next_online_registration_reference(NEW.tenant_id);
    ELSE
        NEW.reference := OLD.reference;
        NEW.submitted_at := OLD.submitted_at;
        NEW.consent_at := OLD.consent_at;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER online_registrations_reference BEFORE INSERT OR UPDATE ON online_registrations FOR EACH ROW EXECUTE FUNCTION online_registrations_before_write();
CREATE TRIGGER online_registrations_updated_at BEFORE UPDATE ON online_registrations FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE online_registrations ENABLE ROW LEVEL SECURITY;
CREATE POLICY online_registrations_tenant ON online_registrations USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
