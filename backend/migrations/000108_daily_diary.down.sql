DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'teacher' AND rp.scope = 'class_section'
  AND rp.permission_code IN ('aca.daily_diary.view', 'aca.daily_diary.create', 'aca.daily_diary.edit', 'aca.daily_diary.delete');

DELETE FROM role_template_permissions
WHERE template_code = 'teacher' AND scope = 'class_section'
  AND permission_code IN ('aca.daily_diary.view', 'aca.daily_diary.create', 'aca.daily_diary.edit', 'aca.daily_diary.delete');

DROP TABLE IF EXISTS daily_diary_entries;
