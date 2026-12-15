-- Restores the grants before 000082: the Teacher's exm.*.* (only on roles that still hold every narrowed grant, so a
-- school's own narrower edit is not widened), and the Registrar back to exm.*.view. Then drops the age criteria.
ALTER TABLE entrance_exam_classes
    DROP CONSTRAINT entrance_exam_classes_age_date_ck,
    DROP CONSTRAINT entrance_exam_classes_age_order_ck,
    DROP COLUMN age_on_date,
    DROP COLUMN max_age_months,
    DROP COLUMN min_age_months;

WITH exm_teacher_narrowed AS (
    SELECT code FROM permissions
    WHERE module = 'exm' AND (resource NOT IN ('entrance_exams', 'entrance_exam_mapping') OR action = 'view')
), removed AS (
    DELETE FROM role_permissions rp
    USING exm_teacher_narrowed n
    WHERE rp.permission_code = n.code
      AND rp.role_id IN (
          SELECT g.role_id FROM role_permissions g
          JOIN roles r ON r.id = g.role_id AND r.tenant_id = g.tenant_id
          JOIN exm_teacher_narrowed x ON x.code = g.permission_code
          WHERE r.template_code = 'teacher' AND NOT r.is_system AND r.deleted_at IS NULL
          GROUP BY g.role_id
          HAVING count(*) = (SELECT count(*) FROM exm_teacher_narrowed))
    RETURNING rp.tenant_id, rp.role_id, rp.scope
)
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT DISTINCT ON (role_id) tenant_id, role_id, 'exm.*.*', scope FROM removed ORDER BY role_id, scope
ON CONFLICT DO NOTHING;

WITH exm_teacher_narrowed AS (
    SELECT code FROM permissions
    WHERE module = 'exm' AND (resource NOT IN ('entrance_exams', 'entrance_exam_mapping') OR action = 'view')
), removed AS (
    DELETE FROM role_template_permissions t
    USING exm_teacher_narrowed n
    WHERE t.template_code = 'teacher' AND t.permission_code = n.code
    RETURNING t.template_code, t.scope
)
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT DISTINCT ON (template_code) template_code, 'exm.*.*', scope FROM removed ORDER BY template_code, scope
ON CONFLICT DO NOTHING;

DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'registrar'
  AND rp.permission_code IN ('exm.entrance_exams.create', 'exm.entrance_exams.edit', 'exm.entrance_exams.delete',
                             'exm.entrance_exam_mapping.create', 'exm.entrance_exam_mapping.edit', 'exm.entrance_exam_mapping.delete');
DELETE FROM role_template_permissions
WHERE template_code = 'registrar'
  AND permission_code IN ('exm.entrance_exams.create', 'exm.entrance_exams.edit', 'exm.entrance_exams.delete',
                          'exm.entrance_exam_mapping.create', 'exm.entrance_exam_mapping.edit', 'exm.entrance_exam_mapping.delete');
