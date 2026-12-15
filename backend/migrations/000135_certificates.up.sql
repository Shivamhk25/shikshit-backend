-- Certificates (CRT-01): a school issues a certificate (bonafide, character, ...) to a student from a certificate
-- template (CRT-03). Issuing renders the template's placeholders with the student's data and keeps that text: the
-- rendered body, the student's name and code, and the signatory are copied onto the certificate, so a later edit of
-- the student or of the template never changes what was issued. An issued certificate cannot be edited or deleted
-- (a trigger enforces it); the only change is to revoke it, with a reason, and to count prints.
--
-- The certificate number (CRT-000012) comes from a per-institute counter that is incremented inside the issuing
-- transaction, like the transfer certificate number: two issues at once take turns, and a number is never reused.
--
-- A certificate holds a child's name, date of birth, class and parents' names: personal data. Only tenant-wide
-- holders of crt.certificates.* may use it (the API refuses a class-section grant) and every read is audited.
-- Permissions crt.certificates.* already exist (000007).
--
-- The Principal held crt.*.* (manage everything under crt). The brief for this item is that the Principal only views
-- certificates, so the wildcard becomes crt.*.view plus manage grants for the templates and report cards. The Registrar
-- and the Admin keep managing certificates.

CREATE TABLE certificate_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value integer NOT NULL DEFAULT 0 CHECK (last_value >= 0)
);
COMMENT ON TABLE certificate_counters IS 'Last certificate number given, per institute (CRT-01). The format is CRT-000012.';
ALTER TABLE certificate_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY certificate_counters_tenant ON certificate_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE certificates (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    certificate_no text NOT NULL CHECK (length(btrim(certificate_no)) BETWEEN 1 AND 30),
    template_id    uuid NOT NULL,
    template_code  text NOT NULL,
    template_title text NOT NULL,
    student_id     uuid NOT NULL,
    student_name   text NOT NULL,
    student_code   text NOT NULL,
    issued_on      date NOT NULL,
    remarks        text CHECK (remarks IS NULL OR length(remarks) <= 500),
    salutation     text,
    body           text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 20000),
    signed_by      text,
    status         text NOT NULL DEFAULT 'issued' CHECK (status IN ('issued', 'revoked')),
    revoked_at     timestamptz,
    revoked_by     uuid,
    revoke_reason  text CHECK (revoke_reason IS NULL OR length(btrim(revoke_reason)) BETWEEN 1 AND 500),
    print_count    integer NOT NULL DEFAULT 0 CHECK (print_count >= 0),
    copies_printed integer NOT NULL DEFAULT 0 CHECK (copies_printed >= print_count),
    last_printed_at timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    created_by     uuid,
    updated_by     uuid,
    deleted_at     timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, template_id) REFERENCES certificate_templates (tenant_id, id),
    FOREIGN KEY (tenant_id, student_id)  REFERENCES students (tenant_id, id),
    CONSTRAINT certificates_revoked_ck CHECK ((status = 'revoked') = (revoked_at IS NOT NULL AND revoke_reason IS NOT NULL))
);
COMMENT ON TABLE certificates IS 'A certificate issued to a student (CRT-01). Personal data of a child: reads are audited. The rendered text is a snapshot; only the status, revocation and print counts ever change.';
CREATE UNIQUE INDEX certificates_no_uq ON certificates (tenant_id, lower(certificate_no));
CREATE INDEX certificates_list_idx ON certificates (tenant_id, created_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX certificates_student_idx ON certificates (tenant_id, student_id) WHERE deleted_at IS NULL;
CREATE INDEX certificates_template_idx ON certificates (tenant_id, template_id) WHERE deleted_at IS NULL;
CREATE TRIGGER certificates_updated_at BEFORE UPDATE ON certificates FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE certificates ENABLE ROW LEVEL SECURITY;
CREATE POLICY certificates_tenant ON certificates USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Next number (CRT-000012). A number already used is skipped.
CREATE FUNCTION next_certificate_number(p_tenant uuid) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
    n    integer;
    code text;
BEGIN
    LOOP
        INSERT INTO certificate_counters (tenant_id, last_value) VALUES (p_tenant, 1)
        ON CONFLICT (tenant_id) DO UPDATE SET last_value = certificate_counters.last_value + 1
        RETURNING last_value INTO n;
        code := 'CRT-' || lpad(n::text, 6, '0');
        EXIT WHEN NOT EXISTS (SELECT 1 FROM certificates WHERE tenant_id = p_tenant AND lower(certificate_no) = lower(code));
    END LOOP;
    RETURN code;
END $$;

-- What was issued never changes, and a certificate is never deleted, not even softly (the application role has no
-- DELETE right on it). A revoked certificate stays revoked and cannot be printed again.
CREATE FUNCTION certificates_before_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.certificate_no IS DISTINCT FROM OLD.certificate_no OR NEW.template_id IS DISTINCT FROM OLD.template_id
       OR NEW.template_code IS DISTINCT FROM OLD.template_code OR NEW.template_title IS DISTINCT FROM OLD.template_title
       OR NEW.student_id IS DISTINCT FROM OLD.student_id OR NEW.student_name IS DISTINCT FROM OLD.student_name
       OR NEW.student_code IS DISTINCT FROM OLD.student_code OR NEW.issued_on IS DISTINCT FROM OLD.issued_on
       OR NEW.remarks IS DISTINCT FROM OLD.remarks OR NEW.salutation IS DISTINCT FROM OLD.salutation
       OR NEW.body IS DISTINCT FROM OLD.body OR NEW.signed_by IS DISTINCT FROM OLD.signed_by
       OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at OR NEW.tenant_id IS DISTINCT FROM OLD.tenant_id THEN
        RAISE EXCEPTION 'an issued certificate cannot be changed' USING ERRCODE = '23514';
    END IF;
    -- who issued and who revoked never change once set; the print counts only go up
    IF (OLD.created_by IS NOT NULL AND NEW.created_by IS DISTINCT FROM OLD.created_by)
       OR (OLD.revoked_by IS NOT NULL AND NEW.revoked_by IS DISTINCT FROM OLD.revoked_by) THEN
        RAISE EXCEPTION 'who issued or revoked a certificate cannot be changed' USING ERRCODE = '23514';
    END IF;
    IF NEW.print_count < OLD.print_count OR NEW.copies_printed < OLD.copies_printed THEN
        RAISE EXCEPTION 'the print counts of a certificate cannot go down' USING ERRCODE = '23514';
    END IF;
    IF OLD.status = 'revoked' AND (NEW.status <> 'revoked' OR NEW.revoked_at IS DISTINCT FROM OLD.revoked_at
       OR NEW.revoke_reason IS DISTINCT FROM OLD.revoke_reason OR NEW.revoked_by IS DISTINCT FROM OLD.revoked_by OR NEW.print_count <> OLD.print_count OR NEW.copies_printed <> OLD.copies_printed) THEN
        RAISE EXCEPTION 'a revoked certificate cannot be changed' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER certificates_before_write BEFORE UPDATE ON certificates FOR EACH ROW EXECUTE FUNCTION certificates_before_write();

REVOKE DELETE ON certificates FROM shikshit_app;
-- The counter is only ever incremented by next_certificate_number (an upsert); it is never deleted.
REVOKE DELETE ON certificate_counters FROM shikshit_app;

-- One row per print, so the school can see who printed how many copies and when.
CREATE TABLE certificate_prints (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    certificate_id uuid NOT NULL,
    copies         integer NOT NULL CHECK (copies BETWEEN 1 AND 50),
    printed_by     uuid,
    printed_at     timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, certificate_id) REFERENCES certificates (tenant_id, id)
);
COMMENT ON TABLE certificate_prints IS 'One row for each time a certificate was printed (CRT-01): how many copies, by whom, when.';
CREATE INDEX certificate_prints_certificate_idx ON certificate_prints (tenant_id, certificate_id, printed_at DESC);
-- Print history is insert-only: the application role can neither change nor delete a row.
REVOKE UPDATE, DELETE ON certificate_prints FROM shikshit_app;
ALTER TABLE certificate_prints ENABLE ROW LEVEL SECURITY;
CREATE POLICY certificate_prints_tenant ON certificate_prints USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Principal: view everything under crt, manage the templates and report cards, but not issue or revoke certificates.
-- Applies to the template (new institutes) and to existing institutes' unedited copies of the Principal role.
WITH removed AS (
    DELETE FROM role_template_permissions WHERE template_code = 'principal' AND permission_code = 'crt.*.*' RETURNING template_code
)
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT DISTINCT r.template_code, g.code, 'tenant'
FROM removed r CROSS JOIN (VALUES ('crt.*.view'), ('crt.certificate_templates.*'), ('crt.print_templates.*'), ('crt.report_card_templates.*'), ('crt.report_cards.*')) AS g(code)
ON CONFLICT DO NOTHING;

WITH removed AS (
    DELETE FROM role_permissions rp
    USING roles r
    WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND rp.permission_code = 'crt.*.*'
      AND r.template_code = 'principal' AND NOT r.is_system AND r.deleted_at IS NULL
    RETURNING rp.tenant_id, rp.role_id
)
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.role_id, g.code, 'tenant'
FROM removed r CROSS JOIN (VALUES ('crt.*.view'), ('crt.certificate_templates.*'), ('crt.print_templates.*'), ('crt.report_card_templates.*'), ('crt.report_cards.*')) AS g(code)
ON CONFLICT DO NOTHING;
