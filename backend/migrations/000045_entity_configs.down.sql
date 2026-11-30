DROP TABLE IF EXISTS entity_configs;
DELETE FROM role_permissions WHERE permission_code LIKE 'ten.entity_configs.%';
DELETE FROM user_permission_overrides WHERE permission_code LIKE 'ten.entity_configs.%';
DELETE FROM permissions WHERE code LIKE 'ten.entity_configs.%';
