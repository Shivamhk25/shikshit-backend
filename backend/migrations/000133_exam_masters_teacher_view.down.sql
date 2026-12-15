-- Gives the Teacher back create, edit and delete on examination types and grade scales, on class sections, as 000082
-- left them: on the template, and on existing Teacher roles that still view the resource on class sections (a school
-- that removed the view as well is not widened).
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT 'teacher', 'exm.' || res || '.' || act, 'class_section'
FROM unnest(ARRAY['examination_types', 'grade_scales']) AS res, unnest(ARRAY['create', 'edit', 'delete']) AS act
WHERE EXISTS (SELECT 1 FROM role_template_permissions t
              WHERE t.template_code = 'teacher' AND t.permission_code = 'exm.' || res || '.view' AND t.scope = 'class_section')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT rp.tenant_id, rp.role_id, 'exm.' || res || '.' || act, 'class_section'
FROM role_permissions rp
JOIN roles r ON r.id = rp.role_id AND r.tenant_id = rp.tenant_id
CROSS JOIN unnest(ARRAY['examination_types', 'grade_scales']) AS res
CROSS JOIN unnest(ARRAY['create', 'edit', 'delete']) AS act
WHERE r.template_code = 'teacher' AND NOT r.is_system AND r.deleted_at IS NULL
  AND rp.scope = 'class_section' AND rp.permission_code = 'exm.' || res || '.view'
ON CONFLICT DO NOTHING;
