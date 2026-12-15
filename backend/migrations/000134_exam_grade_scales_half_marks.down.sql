-- Drops the grade scale links and makes passing marks whole numbers again. Half marks are rounded down, so a passing
-- mark never ends above the maximum.
DROP INDEX examinations_grade_scale_idx;
ALTER TABLE examinations DROP CONSTRAINT examinations_grade_scale_fkey, DROP COLUMN grade_scale_id;
DROP INDEX examination_types_grade_scale_idx;
ALTER TABLE examination_types DROP CONSTRAINT examination_types_grade_scale_fkey, DROP COLUMN grade_scale_id;

ALTER TABLE entrance_exams ALTER COLUMN passing_marks TYPE integer USING floor(passing_marks)::integer;
ALTER TABLE examinations ALTER COLUMN passing_marks TYPE integer USING floor(passing_marks)::integer;
COMMENT ON COLUMN entrance_exams.passing_marks IS NULL;
COMMENT ON COLUMN examinations.passing_marks IS NULL;
