DELETE FROM role_template_permissions WHERE permission_code = 'hrp.staff_contacts.view';
DELETE FROM role_permissions WHERE permission_code = 'hrp.staff_contacts.view';
DELETE FROM user_permission_overrides WHERE permission_code = 'hrp.staff_contacts.view';
DELETE FROM permissions WHERE code = 'hrp.staff_contacts.view';
DROP TABLE IF EXISTS teachers;
