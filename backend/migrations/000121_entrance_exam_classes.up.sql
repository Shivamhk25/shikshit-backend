-- Entrance exam mapping (EXM-08): the classes an entrance exam is for. The year is the exam's, so an applicant
-- registered for one of these classes in that year is a candidate for the exam (EXM-09 will record candidates).
-- A class appears at most once per exam; whether a class may have more than one entrance exam in a year, and
-- registration criteria beyond the class (age, gender, previous school), wait for the founder, so neither is
-- restricted nor stored here. No personal data.
-- Permissions exm.entrance_exam_mapping.* already exist (000007).

CREATE TABLE entrance_exam_classes (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    entrance_exam_id uuid NOT NULL,
    class_id         uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, entrance_exam_id) REFERENCES entrance_exams (tenant_id, id),
    FOREIGN KEY (tenant_id, class_id)         REFERENCES classes (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE entrance_exam_classes IS 'A class an entrance exam is for, in the exam''s academic year (EXM-08).';
CREATE UNIQUE INDEX entrance_exam_classes_uq ON entrance_exam_classes (tenant_id, entrance_exam_id, class_id) WHERE deleted_at IS NULL;
CREATE INDEX entrance_exam_classes_class_idx ON entrance_exam_classes (tenant_id, class_id) WHERE deleted_at IS NULL;
CREATE TRIGGER entrance_exam_classes_updated_at BEFORE UPDATE ON entrance_exam_classes FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE entrance_exam_classes ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_classes_tenant ON entrance_exam_classes USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
