-- Founder answers on entrance exams (A-34):
--   (a) the Principal and the Registrar manage entrance exams and their class mapping; teachers only view them.
--       The Principal already manages through exm.*.* (000006). The Registrar held exm.*.view and now also creates,
--       edits and deletes these two resources, school-wide. The Teacher's exm.*.* (class_section) becomes the same
--       grants without create, edit and delete on these two resources; every other exm grant stays as it was.
--   (c) the only registration criterion beyond the class is the applicant's age on a date: optional youngest and
--       oldest age in whole completed months, and the date the age is measured on (given exactly when an age is).
-- (b) several entrance exams per class per year, all to be passed, and (d) rejected or withdrawn registrations are not
-- candidates, are rules for EXM-04, ADM-05 and EXM-09; nothing is stored for them here.
-- Grants apply to the templates (new institutes) and to existing institutes' unedited copies of the roles, as in
-- 000035 and 000066. Holders' access versions move through the role_permissions triggers (000004).
-- Every exm permission is already in the catalogue (000007). One added later is not reached by the Teacher's explicit
-- grants: the migration that adds it must grant it to the Teacher too.

INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT 'registrar', 'exm.' || r || '.' || a, 'tenant'
FROM unnest(ARRAY['entrance_exams', 'entrance_exam_mapping']) AS r, unnest(ARRAY['create', 'edit', 'delete']) AS a
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT ro.tenant_id, ro.id, 'exm.' || r || '.' || a, 'tenant'
FROM roles ro, unnest(ARRAY['entrance_exams', 'entrance_exam_mapping']) AS r, unnest(ARRAY['create', 'edit', 'delete']) AS a
WHERE ro.template_code = 'registrar' AND ro.deleted_at IS NULL AND NOT ro.is_system
ON CONFLICT DO NOTHING;

WITH removed AS (
    DELETE FROM role_template_permissions
    WHERE template_code = 'teacher' AND permission_code = 'exm.*.*'
    RETURNING template_code, scope
)
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT r.template_code, p.code, r.scope
FROM removed r
JOIN permissions p ON p.module = 'exm' AND (p.resource NOT IN ('entrance_exams', 'entrance_exam_mapping') OR p.action = 'view')
ON CONFLICT DO NOTHING;

WITH removed AS (
    DELETE FROM role_permissions rp
    USING roles r
    WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND rp.permission_code = 'exm.*.*'
      AND r.template_code = 'teacher' AND NOT r.is_system AND r.deleted_at IS NULL
    RETURNING rp.tenant_id, rp.role_id, rp.scope
)
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.role_id, p.code, r.scope
FROM removed r
JOIN permissions p ON p.module = 'exm' AND (p.resource NOT IN ('entrance_exams', 'entrance_exam_mapping') OR p.action = 'view')
ON CONFLICT DO NOTHING;

ALTER TABLE entrance_exam_classes
    ADD COLUMN min_age_months integer CHECK (min_age_months BETWEEN 0 AND 360),
    ADD COLUMN max_age_months integer CHECK (max_age_months BETWEEN 0 AND 360),
    ADD COLUMN age_on_date    date,
    ADD CONSTRAINT entrance_exam_classes_age_order_ck CHECK (max_age_months >= min_age_months),
    ADD CONSTRAINT entrance_exam_classes_age_date_ck CHECK ((min_age_months IS NULL AND max_age_months IS NULL) = (age_on_date IS NULL));
COMMENT ON COLUMN entrance_exam_classes.min_age_months IS 'Youngest age allowed, in whole completed months on age_on_date (founder answer A-34).';
COMMENT ON COLUMN entrance_exam_classes.max_age_months IS 'Oldest age allowed, in whole completed months on age_on_date.';
COMMENT ON COLUMN entrance_exam_classes.age_on_date IS 'The date the applicant''s age is measured on; set exactly when an age is.';
