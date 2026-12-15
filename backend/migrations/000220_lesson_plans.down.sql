DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'teacher' AND rp.scope = 'class_section'
  AND rp.permission_code IN ('aca.lesson_plans.view', 'aca.lesson_plans.create', 'aca.lesson_plans.edit', 'aca.lesson_plans.delete');

DELETE FROM role_template_permissions
WHERE template_code = 'teacher' AND scope = 'class_section'
  AND permission_code IN ('aca.lesson_plans.view', 'aca.lesson_plans.create', 'aca.lesson_plans.edit', 'aca.lesson_plans.delete');

DROP TABLE IF EXISTS lesson_plans;
