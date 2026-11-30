-- Fee insights for teachers (founder answer, FEE-07 follow-up): a class teacher sees the fee position of the class
-- sections assigned to them (scope class_section; the API narrows the figures to those sections). The register, the
-- counter, payments and refunds stay school-wide grants only. Templates (new institutes) and the unedited copies of the
-- teacher role in existing institutes.
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('teacher', 'fee.fee_insights.view', 'class_section')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, 'fee.fee_insights.view', 'class_section'
FROM roles r
WHERE r.template_code = 'teacher' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
