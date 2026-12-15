-- Give the Principal crt.*.* back (templates and existing institutes), then drop the certificate tables.
DELETE FROM role_template_permissions WHERE template_code = 'principal'
  AND permission_code IN ('crt.*.view', 'crt.certificate_templates.*', 'crt.print_templates.*', 'crt.report_card_templates.*', 'crt.report_cards.*');
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES ('principal', 'crt.*.*', 'tenant') ON CONFLICT DO NOTHING;

WITH moved AS (
    DELETE FROM role_permissions rp
    USING roles r
    WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'principal' AND NOT r.is_system AND r.deleted_at IS NULL
      AND rp.permission_code IN ('crt.*.view', 'crt.certificate_templates.*', 'crt.print_templates.*', 'crt.report_card_templates.*', 'crt.report_cards.*')
    RETURNING rp.tenant_id, rp.role_id
)
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT DISTINCT tenant_id, role_id, 'crt.*.*', 'tenant' FROM moved
ON CONFLICT DO NOTHING;

DROP TABLE certificate_prints;
DROP TABLE certificates;
DROP FUNCTION certificates_before_write();
DROP FUNCTION next_certificate_number(uuid);
DROP TABLE certificate_counters;
