-- Print templates (CRT-05): the school's settings for a document the product prints (a fee receipt, a transfer
-- certificate): its title, a small-print note, who signs it, how many copies go on a page, a footer and a QR code.
-- At most one live template per document kind is the default, enforced by print_templates_one_default_uq. Notes may
-- use the tokens of their kind (GET /print-templates/tokens/{kind}); the service checks them. Templates are school
-- data, institute-wide. Permissions crt.print_templates.* already exist (000007).
-- The printed documents do not use these templates yet (later work).

CREATE TABLE print_templates (
    id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code                   text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    document_kind          text NOT NULL CHECK (document_kind IN ('fee_receipt', 'transfer_certificate')),
    title                  text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 150),
    note                   text CHECK (note IS NULL OR length(note) <= 1000),
    note_only_when_applies boolean NOT NULL DEFAULT false,
    signed_by              text CHECK (signed_by IS NULL OR length(signed_by) <= 100),
    per_page               integer NOT NULL DEFAULT 1 CHECK (per_page BETWEEN 1 AND 4),
    footer_note            text CHECK (footer_note IS NULL OR length(footer_note) <= 500),
    description            text CHECK (description IS NULL OR length(description) <= 500),
    is_default             boolean NOT NULL DEFAULT false,
    print_qr               boolean NOT NULL DEFAULT false,
    status                 text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    created_by             uuid,
    updated_by             uuid,
    deleted_at             timestamptz,
    UNIQUE (tenant_id, id),
    CHECK (NOT is_default OR status = 'active'),
    CHECK (note IS NULL OR note !~ '<\s*/?\s*[A-Za-z!?]'),
    CHECK (footer_note IS NULL OR footer_note !~ '<\s*/?\s*[A-Za-z!?]')
);
COMMENT ON TABLE print_templates IS 'Settings of a printed document (CRT-05); at most one default per document kind per institute.';
CREATE UNIQUE INDEX print_templates_tenant_code_uq ON print_templates (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX print_templates_one_default_uq ON print_templates (tenant_id, document_kind) WHERE is_default AND deleted_at IS NULL;
CREATE TRIGGER print_templates_updated_at BEFORE UPDATE ON print_templates FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE print_templates ENABLE ROW LEVEL SECURITY;
CREATE POLICY print_templates_tenant ON print_templates USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
