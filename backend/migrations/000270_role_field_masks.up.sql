-- IAM-07 field-level visibility. One row says whether holders of a role see one sensitive field, overriding the
-- field's default (the catalogue of maskable fields lives in code: internal/platform/authz/fieldmasks.go).
-- A user sees a field when any of their roles does; a role without a row uses the field's default.
CREATE TABLE role_field_masks (
    tenant_id  uuid        NOT NULL,
    role_id    uuid        NOT NULL,
    resource   text        NOT NULL CHECK (resource ~ '^[a-z][a-z0-9_.]*$'),
    field      text        NOT NULL CHECK (field ~ '^[a-z][a-z0-9_]*$'),
    visible    boolean     NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (role_id, resource, field),
    FOREIGN KEY (tenant_id, role_id) REFERENCES roles (tenant_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE role_field_masks IS 'Per-role override of a sensitive field''s default visibility (IAM-07). Changes bump the access version of every holder of the role.';
ALTER TABLE role_field_masks ENABLE ROW LEVEL SECURITY;
CREATE POLICY role_field_masks_tenant ON role_field_masks USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TRIGGER role_field_masks_bump_ins AFTER INSERT ON role_field_masks REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_role_holders_new();
CREATE TRIGGER role_field_masks_bump_upd AFTER UPDATE ON role_field_masks REFERENCING NEW TABLE AS new_rows OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_role_holders_new();
CREATE TRIGGER role_field_masks_bump_del AFTER DELETE ON role_field_masks REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_role_holders_old();
