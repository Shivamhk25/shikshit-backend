-- Entity configs (TEN-02): small institute-specific lists such as houses or visit purposes, each entry belonging to
-- one config type from a fixed set. Permissions ten.entity_configs.*: only the Admin template reaches them (its
-- *.*.* grant). The ten module itself was added to the plans by 000040.

INSERT INTO permissions (code, module, resource, action, sensitive)
SELECT 'ten.entity_configs.' || a, 'ten', 'entity_configs', a, false
FROM unnest(ARRAY['view', 'create', 'edit', 'delete']) AS a
ON CONFLICT (code) DO NOTHING;

CREATE TABLE entity_configs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    config_type text NOT NULL CHECK (config_type IN ('house', 'leave_reason', 'visit_purpose', 'document_kind', 'complaint_type')),
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 30),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    description text CHECK (description IS NULL OR length(description) <= 500),
    sort_order  integer NOT NULL DEFAULT 0 CHECK (sort_order BETWEEN 0 AND 100000),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE entity_configs IS 'Institute-specific option lists (TEN-02), one row per entry; config_type picks the list.';
CREATE UNIQUE INDEX entity_configs_tenant_type_code_uq ON entity_configs (tenant_id, config_type, lower(code)) WHERE deleted_at IS NULL;
CREATE INDEX entity_configs_tenant_type_idx ON entity_configs (tenant_id, config_type, sort_order, name) WHERE deleted_at IS NULL;
CREATE TRIGGER entity_configs_updated_at BEFORE UPDATE ON entity_configs FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE entity_configs ENABLE ROW LEVEL SECURITY;
CREATE POLICY entity_configs_tenant ON entity_configs USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
