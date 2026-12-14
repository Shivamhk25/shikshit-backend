-- Assignment submissions (ASG-03): a student's work for one assignment, as recorded by the school. One live submission
-- per student and assignment. The student must be enrolled in the assignment's class section; that and a teacher's
-- class-section limit are checked by the service. A score and remarks about a child's work are personal data: reads
-- are audited. Permissions asg.assignment_submissions.* exist (000007).

CREATE TABLE assignment_submissions (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    assignment_id    uuid NOT NULL,
    student_id       uuid NOT NULL,
    submitted_on     date NOT NULL,
    reference        text CHECK (reference IS NULL OR length(reference) <= 500),
    obtained_score   numeric(7, 2) CHECK (obtained_score IS NULL OR obtained_score >= 0),
    stage            text NOT NULL DEFAULT 'submitted' CHECK (stage IN ('submitted', 'reviewed', 'returned')),
    remarks          text CHECK (remarks IS NULL OR length(remarks) <= 1000),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, assignment_id) REFERENCES assignments (tenant_id, id),
    FOREIGN KEY (tenant_id, student_id)    REFERENCES students (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE assignment_submissions IS 'A student''s work for one assignment, recorded by the school (ASG-03). Personal data of a child.';
CREATE UNIQUE INDEX assignment_submissions_one_uq ON assignment_submissions (tenant_id, assignment_id, student_id) WHERE deleted_at IS NULL;
CREATE INDEX assignment_submissions_student_idx ON assignment_submissions (tenant_id, student_id, submitted_on DESC) WHERE deleted_at IS NULL;
CREATE TRIGGER assignment_submissions_updated_at BEFORE UPDATE ON assignment_submissions FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE assignment_submissions ENABLE ROW LEVEL SECURITY;
CREATE POLICY assignment_submissions_tenant ON assignment_submissions USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
