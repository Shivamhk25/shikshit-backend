-- Examination types (EXM-10): the kinds of examination a school holds (Unit test, Half-yearly, Annual, Practical).
-- Weightage is the share of the type in a final result, in basis points (25% = 2500, at most 10000). How weightages
-- combine into a result is decided when report cards are built; this table only stores the school's numbers.
-- Permissions exm.examination_types.* already exist (000007).

CREATE TABLE examination_types (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    weightage   integer NOT NULL CHECK (weightage BETWEEN 0 AND 10000),
    description text CHECK (description IS NULL OR length(description) <= 500),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE examination_types IS 'Kinds of examination a school holds, with their weightage in basis points (EXM-10).';
CREATE UNIQUE INDEX examination_types_tenant_code_uq ON examination_types (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER examination_types_updated_at BEFORE UPDATE ON examination_types FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE examination_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY examination_types_tenant ON examination_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
