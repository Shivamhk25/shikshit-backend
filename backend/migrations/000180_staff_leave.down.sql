DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code IS NOT NULL AND r.template_code NOT IN ('admin', 'parent', 'student')
  AND rp.permission_code IN ('stf.my_leave.view', 'stf.my_leave.create') AND rp.scope = 'self';
DELETE FROM role_template_permissions
WHERE template_code NOT IN ('admin', 'parent', 'student') AND scope = 'self' AND permission_code IN ('stf.my_leave.view', 'stf.my_leave.create');
DROP TABLE IF EXISTS staff_leave_requests;
DROP TABLE IF EXISTS staff_leave_types;
