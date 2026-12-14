-- Teacher subject mappings (ACA-32): which teacher takes which subject in which class section for an academic year,
-- and how many periods a week. Staff are users of the institute until the teacher master (ACA-23) exists. More than one
-- teacher may take a subject in a section (the unique key is per teacher); no weekly load cap is enforced (open
-- question in the PR). The permissions aca.teacher_subject_mappings.* are already in the catalog (000007), and the
-- teacher template holds aca.*.view with scope class_section, so teachers read only their own sections' rows.

CREATE TABLE teacher_subject_mappings (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    class_section_id uuid NOT NULL,
    subject_id       uuid NOT NULL,
    teacher_id       uuid NOT NULL,
    periods_per_week smallint CHECK (periods_per_week IS NULL OR periods_per_week BETWEEN 0 AND 60),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, class_section_id) REFERENCES class_section_mappings (tenant_id, id),
    FOREIGN KEY (tenant_id, subject_id)       REFERENCES subjects (tenant_id, id),
    FOREIGN KEY (tenant_id, teacher_id)       REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE teacher_subject_mappings IS 'A teacher takes a subject in a class section for the section''s academic year (ACA-32).';
CREATE UNIQUE INDEX teacher_subject_mappings_uq ON teacher_subject_mappings (tenant_id, class_section_id, subject_id, teacher_id) WHERE deleted_at IS NULL;
CREATE INDEX teacher_subject_mappings_teacher_idx ON teacher_subject_mappings (tenant_id, teacher_id) WHERE deleted_at IS NULL;
CREATE TRIGGER teacher_subject_mappings_updated_at BEFORE UPDATE ON teacher_subject_mappings FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE teacher_subject_mappings ENABLE ROW LEVEL SECURITY;
CREATE POLICY teacher_subject_mappings_tenant ON teacher_subject_mappings USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
