-- Founder answer A-30 (a): teachers only view examination types and grade scales (with their bands, which share the
-- grade_scales permissions). Migration 000082 turned the Teacher's exm.*.* into explicit grants on class sections; this
-- deletes the create, edit and delete grants on these two resources from the template (new institutes) and from
-- existing institutes' copies of the Teacher role. Only the grants 000082 gave (scope class_section) are removed, so a
-- school that granted its Teacher role these writes school-wide on purpose keeps them. Teachers keep managing the
-- examinations of their own class sections. Holders' access versions move through the role_permissions triggers (000004).

DELETE FROM role_template_permissions
WHERE template_code = 'teacher' AND scope = 'class_section'
  AND permission_code IN ('exm.examination_types.create', 'exm.examination_types.edit', 'exm.examination_types.delete',
                          'exm.grade_scales.create', 'exm.grade_scales.edit', 'exm.grade_scales.delete');

DELETE FROM role_permissions rp
USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id
  AND r.template_code = 'teacher' AND NOT r.is_system AND r.deleted_at IS NULL
  AND rp.scope = 'class_section'
  AND rp.permission_code IN ('exm.examination_types.create', 'exm.examination_types.edit', 'exm.examination_types.delete',
                             'exm.grade_scales.create', 'exm.grade_scales.edit', 'exm.grade_scales.delete');
