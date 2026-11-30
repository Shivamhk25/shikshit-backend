DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'teacher' AND rp.scope = 'tenant'
  AND rp.permission_code IN ('exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit');
DELETE FROM role_template_permissions WHERE template_code = 'teacher' AND scope = 'tenant'
  AND permission_code IN ('exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit');
DROP TABLE IF EXISTS entrance_exam_registrations;
DROP FUNCTION IF EXISTS entrance_exam_registrations_assign_roll();
DROP TABLE IF EXISTS entrance_exam_roll_counters;
