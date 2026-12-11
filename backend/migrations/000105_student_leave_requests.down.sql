DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code IN ('parent', 'student')
  AND rp.permission_code IN ('slf.leave_and.view', 'slf.leave_and.create')
  AND rp.scope = CASE r.template_code WHEN 'parent' THEN 'own_children' ELSE 'self' END;

DELETE FROM role_template_permissions
WHERE (template_code = 'parent' AND scope = 'own_children' OR template_code = 'student' AND scope = 'self')
  AND permission_code IN ('slf.leave_and.view', 'slf.leave_and.create');

DROP TABLE IF EXISTS student_leave_requests;
