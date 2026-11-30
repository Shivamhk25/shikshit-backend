DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'teacher'
  AND rp.permission_code = 'fee.fee_insights.view' AND rp.scope = 'class_section';

DELETE FROM role_template_permissions WHERE template_code = 'teacher' AND permission_code = 'fee.fee_insights.view' AND scope = 'class_section';
