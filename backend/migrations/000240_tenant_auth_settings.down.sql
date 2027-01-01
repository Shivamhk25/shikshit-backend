DELETE FROM role_permissions WHERE permission_code IN ('iam.sign_in.view', 'iam.sign_in.manage');
DROP TABLE IF EXISTS tenant_auth_settings;
DELETE FROM permissions WHERE code IN ('iam.sign_in.view', 'iam.sign_in.manage');
