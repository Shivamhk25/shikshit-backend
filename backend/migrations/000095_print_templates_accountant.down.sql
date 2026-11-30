-- Takes back the Accountant's print template grant of 000095, from the template and the Accountant role copies.
DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'accountant'
  AND rp.permission_code = 'crt.print_templates.*' AND rp.scope = 'tenant';

DELETE FROM role_template_permissions WHERE template_code = 'accountant' AND permission_code = 'crt.print_templates.*' AND scope = 'tenant';
