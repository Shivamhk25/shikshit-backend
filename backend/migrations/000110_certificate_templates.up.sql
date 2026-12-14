-- Certificate templates (CRT-03): the wording a school uses for the certificates it issues to students (bonafide,
-- character, conduct and so on). The body is plain text with placeholders such as {{student.name}}; it is never HTML.
-- The service refuses an unknown placeholder and any HTML tag; the check below is a backstop for the tag rule.
-- Templates are school data, not a child's data, so they are institute-wide (no class-section narrowing).
-- Permissions crt.certificate_templates.* already exist (000007); Principal and Registrar manage them (crt.*.*),
-- a Teacher reads them (crt.*.view), the Admin through its *.*.* grant.

CREATE TABLE certificate_templates (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    title       text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 150),
    signed_by   text CHECK (signed_by IS NULL OR length(signed_by) <= 100),
    print_qr    boolean NOT NULL DEFAULT false,
    salutation  text CHECK (salutation IS NULL OR length(salutation) <= 200),
    description text CHECK (description IS NULL OR length(description) <= 500),
    body        text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 10000 AND body !~ '<\s*/?\s*[A-Za-z!?]'),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE certificate_templates IS 'Wording of student certificates (CRT-03): plain text with {{placeholders}}, never HTML.';
CREATE UNIQUE INDEX certificate_templates_tenant_code_uq ON certificate_templates (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER certificate_templates_updated_at BEFORE UPDATE ON certificate_templates FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE certificate_templates ENABLE ROW LEVEL SECURITY;
CREATE POLICY certificate_templates_tenant ON certificate_templates USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
