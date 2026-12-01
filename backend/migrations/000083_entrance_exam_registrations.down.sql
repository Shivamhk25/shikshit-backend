DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'teacher' AND rp.scope = 'tenant'
  AND rp.permission_code IN ('exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit');
DELETE FROM role_template_permissions WHERE template_code = 'teacher' AND scope = 'tenant'
  AND permission_code IN ('exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit');
-- back to the class_section grants that 000082 left the teacher with
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT 'teacher', c, 'class_section' FROM unnest(ARRAY['exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit']) AS c
ON CONFLICT DO NOTHING;
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, c, 'class_section' FROM roles r, unnest(ARRAY['exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit']) AS c
WHERE r.template_code = 'teacher' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
DROP TABLE IF EXISTS entrance_exam_registrations;
DROP FUNCTION IF EXISTS entrance_exam_registrations_assign_roll();
DROP TABLE IF EXISTS entrance_exam_roll_counters;
