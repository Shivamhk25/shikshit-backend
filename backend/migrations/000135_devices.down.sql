DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND rp.scope = 'tenant'
  AND ((r.template_code IN ('transport_manager', 'warden') AND rp.permission_code IN ('dev.*.*', 'dev.device_management.*'))
    OR (r.template_code = 'principal' AND rp.permission_code = 'dev.*.view'));
DELETE FROM role_template_permissions WHERE scope = 'tenant' AND (
    (template_code IN ('transport_manager', 'warden') AND permission_code IN ('dev.*.*', 'dev.device_management.*')) OR (template_code = 'principal' AND permission_code = 'dev.*.view'));
DELETE FROM role_template_permissions WHERE permission_code LIKE 'dev.devices\_%';
DELETE FROM role_permissions WHERE permission_code LIKE 'dev.devices\_%';
DELETE FROM permissions WHERE code LIKE 'dev.devices\_%';
DROP TABLE IF EXISTS device_credentials;
DROP TABLE IF EXISTS devices;
DROP TYPE IF EXISTS device_class;
