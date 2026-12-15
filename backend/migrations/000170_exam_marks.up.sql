-- Marks collection (EXM-01, first slice): the marks of one examination (one paper of one subject for one class
-- section) per student, saved as drafts. PROVISIONAL number: renumber at merge with ops/migration-renumber.sh (decision 0033).
-- Submit, approve, lock and correct are EXM-06 and are not built. The state column only reserves the words; this slice
-- writes 'draft' and refuses to touch a row in any other state, so the later approval cannot be overwritten by a save.
-- Permissions exm.marks_collection.* already exist (000007); teachers hold them on class sections through exm.*.*.
-- Grades are not stored: they are derived from the examination's grade scale when the sheet is read (A-30 e).

CREATE TABLE exam_marks (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    examination_id uuid NOT NULL,
    student_id     uuid NOT NULL,
    status         text NOT NULL CHECK (status IN ('entered', 'absent', 'exempt')),
    marks          numeric(6, 2) CHECK (marks IS NULL OR marks >= 0),
    state          text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'submitted', 'approved')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    created_by     uuid,
    updated_by     uuid,
    FOREIGN KEY (tenant_id, examination_id) REFERENCES examinations (tenant_id, id),
    FOREIGN KEY (tenant_id, student_id)     REFERENCES students (tenant_id, id),
    UNIQUE (tenant_id, examination_id, student_id),
    -- marks exist exactly when the student sat the paper
    CHECK ((status = 'entered') = (marks IS NOT NULL))
);
COMMENT ON TABLE exam_marks IS 'One student''s draft marks for one examination, or an absent or exempt marker (EXM-01). No soft delete: rows are replaced, never removed.';
CREATE INDEX exam_marks_student_idx ON exam_marks (tenant_id, student_id);
CREATE TRIGGER exam_marks_updated_at BEFORE UPDATE ON exam_marks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE exam_marks ENABLE ROW LEVEL SECURITY;
CREATE POLICY exam_marks_tenant ON exam_marks USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
