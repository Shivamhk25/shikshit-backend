-- Founder answer A-30:
--   (d) half marks: the passing marks of examinations (EXM-02) and entrance exams (EXM-03) take up to two decimals
--       (32.5), still between 0 and the maximum; maximum marks stay whole numbers. The service refuses more than two
--       decimals rather than letting numeric(6,2) round them.
--   (e) the grade scale of an examination: an optional scale on each examination type and an optional override on each
--       examination; the effective scale is the override, else the type's. The service accepts only active scales and
--       refuses to delete a scale a live type or examination uses (409 in_use).

ALTER TABLE examinations ALTER COLUMN passing_marks TYPE numeric(6, 2);
ALTER TABLE entrance_exams ALTER COLUMN passing_marks TYPE numeric(6, 2);
COMMENT ON COLUMN examinations.passing_marks IS 'Up to two decimals (32.5), between 0 and max_marks (founder answer A-30 d).';
COMMENT ON COLUMN entrance_exams.passing_marks IS 'Up to two decimals (32.5), between 0 and max_marks (founder answer A-30 d).';

ALTER TABLE examination_types
    ADD COLUMN grade_scale_id uuid,
    ADD CONSTRAINT examination_types_grade_scale_fkey FOREIGN KEY (tenant_id, grade_scale_id) REFERENCES grade_scales (tenant_id, id);
COMMENT ON COLUMN examination_types.grade_scale_id IS 'The grade scale examinations of this type use unless an examination names its own (A-30 e).';
CREATE INDEX examination_types_grade_scale_idx ON examination_types (tenant_id, grade_scale_id) WHERE grade_scale_id IS NOT NULL AND deleted_at IS NULL;

ALTER TABLE examinations
    ADD COLUMN grade_scale_id uuid,
    ADD CONSTRAINT examinations_grade_scale_fkey FOREIGN KEY (tenant_id, grade_scale_id) REFERENCES grade_scales (tenant_id, id);
COMMENT ON COLUMN examinations.grade_scale_id IS 'Overrides the examination type''s grade scale for this examination (A-30 e).';
CREATE INDEX examinations_grade_scale_idx ON examinations (tenant_id, grade_scale_id) WHERE grade_scale_id IS NOT NULL AND deleted_at IS NULL;
