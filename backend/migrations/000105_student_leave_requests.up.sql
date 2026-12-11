-- Leave and absence requests (SLF-08): a parent (or a student account) asks the school to excuse their child for some
-- days. Each request writes a student absence report (000048, stage 'reported', excuse requested) and an approval
-- request of type 'student.leave' (000028); this table links the three and keeps the parent's side of the story
-- (pending, approved, rejected, withdrawn). The reason can be about health: personal data of a child, every read is
-- audited. Approving or rejecting never changes attendance marks (founder A-38).

CREATE TABLE student_leave_requests (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    student_id          uuid NOT NULL,
    absence_report_id   uuid NOT NULL,
    approval_request_id uuid,
    first_day_away      date NOT NULL,
    last_day_away       date NOT NULL,
    reason              text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    status              text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'withdrawn')),
    decision_note       text CHECK (decision_note IS NULL OR length(decision_note) <= 1000),
    requested_by        uuid NOT NULL,
    decided_by          uuid,
    decided_at          timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    deleted_at          timestamptz,
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, absence_report_id) REFERENCES student_absence_reports (tenant_id, id),
    FOREIGN KEY (tenant_id, approval_request_id) REFERENCES approval_requests (tenant_id, id),
    FOREIGN KEY (tenant_id, requested_by) REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, decided_by) REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, absence_report_id),
    CONSTRAINT student_leave_requests_days_ck CHECK (last_day_away >= first_day_away)
);
COMMENT ON TABLE student_leave_requests IS 'A parent''s or student''s request to excuse days away (SLF-08), linking its absence report and approval request. Personal data of a child.';
CREATE INDEX student_leave_requests_student_idx ON student_leave_requests (tenant_id, student_id, first_day_away DESC) WHERE deleted_at IS NULL;
CREATE INDEX student_leave_requests_approval_idx ON student_leave_requests (tenant_id, approval_request_id);
CREATE TRIGGER student_leave_requests_updated_at BEFORE UPDATE ON student_leave_requests FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE student_leave_requests ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_leave_requests_tenant ON student_leave_requests USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- The Parent and Student templates already hold slf.*.* (000006). The two leave permissions are also granted by name,
-- to the templates (new institutes) and to the institutes' unedited copies of those roles, so that a school narrowing
-- the wildcard later keeps leave requests on until it turns them off itself.
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('parent', 'slf.leave_and.view', 'own_children'), ('parent', 'slf.leave_and.create', 'own_children'),
    ('student', 'slf.leave_and.view', 'self'), ('student', 'slf.leave_and.create', 'self')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, p.code, CASE r.template_code WHEN 'parent' THEN 'own_children' ELSE 'self' END
FROM roles r CROSS JOIN (VALUES ('slf.leave_and.view'), ('slf.leave_and.create')) AS p(code)
WHERE r.template_code IN ('parent', 'student') AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
