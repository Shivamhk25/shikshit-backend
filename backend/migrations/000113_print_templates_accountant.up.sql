-- Founder answer A-37 (a): the Accountant manages print templates of every document kind (fee receipts, transfer
-- certificates), school-wide; certificate templates stay with the Registrar and the Principal. Applies to the
-- template (new institutes) and to existing institutes' unedited copies of the Accountant role, as in 000062. Holders'
-- access versions move through the role_permissions triggers (000004).
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('accountant', 'crt.print_templates.*', 'tenant')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, 'crt.print_templates.*', 'tenant'
FROM roles r
WHERE r.template_code = 'accountant' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
