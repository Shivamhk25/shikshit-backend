-- 000099_staff_profiles: a staff member's own profile and documents (STF-02, CTO defaults A-39).
-- staff_profiles holds what a staff member may change about themself: preferred name, personal phone and email, home
-- address and at most 3 emergency contacts. Legal name, login email, roles, staff type, employee code and joining date
-- stay where they are (users, roles, later HR records) and are read-only here.
-- staff_documents says which uploaded files (files, purpose staff_document) belong to which staff member. The bytes
-- live in object storage under a key per institute and per user (decision 0020).
-- Both tables are institute-scoped with row-level security and composite tenant foreign keys; rows are soft-deleted.

CREATE TABLE staff_profiles (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id            uuid NOT NULL,
    preferred_name     text CHECK (length(btrim(preferred_name)) BETWEEN 1 AND 100),
    personal_phone     text CHECK (personal_phone ~ '^\+?[0-9 ()-]{7,20}$'),
    personal_email     text CHECK (length(personal_email) BETWEEN 3 AND 254 AND position('@' IN personal_email) > 1),
    address            text CHECK (length(btrim(address)) BETWEEN 1 AND 500),
    emergency_contacts jsonb NOT NULL DEFAULT '[]'::jsonb
                       CHECK (jsonb_typeof(emergency_contacts) = 'array' AND jsonb_array_length(emergency_contacts) <= 3),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    updated_by         uuid,
    deleted_at         timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id)
);
COMMENT ON TABLE staff_profiles IS 'A staff member''s self-edited profile (STF-02): one live row per user. emergency_contacts is an array of at most 3 {name, relation, phone}; the API validates each item.';
CREATE UNIQUE INDEX staff_profiles_user_uq ON staff_profiles (tenant_id, user_id) WHERE deleted_at IS NULL;
CREATE TRIGGER staff_profiles_updated_at BEFORE UPDATE ON staff_profiles FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE staff_profiles ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_profiles_tenant ON staff_profiles USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Add 'staff_document' to the files purposes without restating the others, so this migration does not undo a purpose
-- another migration added before it.
DO $$
DECLARE def text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint WHERE conrelid = 'files'::regclass AND conname = 'files_purpose_check';
    IF position('''staff_document''' IN def) = 0 THEN
        ALTER TABLE files DROP CONSTRAINT files_purpose_check;
        EXECUTE 'ALTER TABLE files ADD CONSTRAINT files_purpose_check ' || replace(def, 'ARRAY[', 'ARRAY[''staff_document''::text, ');
    END IF;
END $$;

CREATE TABLE staff_documents (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id     uuid NOT NULL,
    title       text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 120),
    file_id     uuid NOT NULL,
    uploaded_by uuid,
    uploaded_at timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz,
    deleted_by  uuid,
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, file_id),
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, file_id) REFERENCES files (tenant_id, id)
);
COMMENT ON TABLE staff_documents IS 'A staff member''s own documents (STF-02). The bytes are in files (purpose staff_document). Soft-deleted rows keep who and when; the object is removed from storage.';
CREATE INDEX staff_documents_user_idx ON staff_documents (tenant_id, user_id, uploaded_at DESC) WHERE deleted_at IS NULL;
ALTER TABLE staff_documents ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_documents_tenant ON staff_documents USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- The permissions are in the catalog (000007). Every staff template already holds stf.*.* with scope self; the explicit
-- grants make the profile survive a school narrowing that wildcard. Parent and Student get nothing (staff only); Admin
-- holds every permission already. Templates (new institutes) and the existing copies of those roles.
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT t.code, 'stf.my_profile.' || a, 'self'
FROM role_templates t, unnest(ARRAY['view', 'edit', 'create', 'delete']) AS a
WHERE t.code NOT IN ('admin', 'parent', 'student')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, 'stf.my_profile.' || a, 'self'
FROM roles r, unnest(ARRAY['view', 'edit', 'create', 'delete']) AS a
WHERE r.template_code IS NOT NULL AND r.template_code NOT IN ('admin', 'parent', 'student')
  AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
