-- Fee categories (FEE-10) and fee types (FEE-09): the masters every fee structure, schedule and receipt refers to.
-- A category groups fee types (Tuition, Transport, Exam). A fee type is one charge with how often it is billed and who
-- it applies to. Permissions fee.fee_category.* and fee.fee_types.* already exist (000007).

CREATE TABLE fee_categories (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    description text CHECK (description IS NULL OR length(description) <= 500),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE fee_categories IS 'Groups of fee types, such as Tuition or Transport (FEE-10).';
CREATE UNIQUE INDEX fee_categories_tenant_code_uq ON fee_categories (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER fee_categories_updated_at BEFORE UPDATE ON fee_categories FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE fee_categories ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_categories_tenant ON fee_categories USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE fee_types (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code          text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name          text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    category_id   uuid NOT NULL,
    frequency     text NOT NULL CHECK (frequency IN ('once', 'monthly', 'quarterly', 'half_yearly', 'annually')),
    applicability text NOT NULL CHECK (applicability IN ('all', 'new_students', 'existing_students', 'optional')),
    is_refundable boolean NOT NULL DEFAULT false,
    description   text CHECK (description IS NULL OR length(description) <= 500),
    status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    FOREIGN KEY (tenant_id, category_id) REFERENCES fee_categories (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE fee_types IS 'One charge, such as Tuition fee or Bus fee, with how often it is billed and who it applies to (FEE-09).';
CREATE UNIQUE INDEX fee_types_tenant_code_uq ON fee_types (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE INDEX fee_types_category_idx ON fee_types (tenant_id, category_id) WHERE deleted_at IS NULL;
CREATE TRIGGER fee_types_updated_at BEFORE UPDATE ON fee_types FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE fee_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_types_tenant ON fee_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
