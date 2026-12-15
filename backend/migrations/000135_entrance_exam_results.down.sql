DROP TABLE entrance_exam_result_corrections;
DROP TABLE entrance_exam_results;
DROP TABLE entrance_exam_result_publications;
DROP FUNCTION entrance_exam_results_frozen();
DROP FUNCTION entrance_exam_append_only();
DROP INDEX entrance_exam_registrations_with_exam_uq;
DELETE FROM role_permissions WHERE permission_code = 'exm.entrance_exam_results.create' AND role_id IN (SELECT id FROM roles WHERE template_code = 'registrar' AND NOT is_system);
DELETE FROM role_template_permissions WHERE template_code = 'registrar' AND permission_code = 'exm.entrance_exam_results.create';
-- give the Teacher template and the teacher roles that still hold the other class-section exm grants the results grants back (000082)
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT 'teacher', 'exm.entrance_exam_results.' || a, 'class_section' FROM unnest(ARRAY['view', 'create', 'edit', 'delete']) AS a
ON CONFLICT DO NOTHING;
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT g.tenant_id, g.role_id, 'exm.entrance_exam_results.' || a, 'class_section'
FROM role_permissions g JOIN roles r ON r.id = g.role_id AND r.tenant_id = g.tenant_id, unnest(ARRAY['view', 'create', 'edit', 'delete']) AS a
WHERE g.permission_code = 'exm.entrance_exams.view' AND g.scope = 'class_section' AND r.template_code = 'teacher' AND NOT r.is_system AND r.deleted_at IS NULL
ON CONFLICT DO NOTHING;
