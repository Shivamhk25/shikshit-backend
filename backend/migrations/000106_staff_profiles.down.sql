-- Removes the explicit grants (stf.*.* stays), the documents (their files first) and the profiles.
DELETE FROM role_permissions rp
USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id
  AND r.template_code IS NOT NULL AND r.template_code NOT IN ('admin', 'parent', 'student') AND NOT r.is_system
  AND rp.permission_code IN ('stf.my_profile.view', 'stf.my_profile.edit', 'stf.my_profile.create', 'stf.my_profile.delete');

DELETE FROM role_template_permissions
WHERE template_code NOT IN ('admin', 'parent', 'student')
  AND permission_code IN ('stf.my_profile.view', 'stf.my_profile.edit', 'stf.my_profile.create', 'stf.my_profile.delete');

DROP TABLE IF EXISTS staff_documents;
DELETE FROM files WHERE purpose = 'staff_document';

DO $$
DECLARE def text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint WHERE conrelid = 'files'::regclass AND conname = 'files_purpose_check';
    IF position('''staff_document''' IN def) > 0 THEN
        ALTER TABLE files DROP CONSTRAINT files_purpose_check;
        EXECUTE 'ALTER TABLE files ADD CONSTRAINT files_purpose_check ' || replace(def, '''staff_document''::text, ', '');
    END IF;
END $$;

DROP TABLE IF EXISTS staff_profiles;
