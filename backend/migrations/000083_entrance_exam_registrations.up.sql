-- Entrance exam registrations (EXM-09): an applicant (an admission registration, REG-000045, ADM-06) is a candidate
-- for one entrance exam (EXM-03) and gets a roll number for it. The applicant's name and class are read from the
-- admission registration, never copied here, so the row holds no personal data of its own; the API still treats the
-- list as personal data (tenant-wide grants only, audited reads), because it shows the applicant's name.
-- Roll numbers are given by the database per exam (1, 2, 3 ...), taken inside the creating transaction from a counter
-- row like EEX- numbers (000075), and never reused or reassigned: a withdrawn candidate keeps the number.
-- A candidate is registered or withdrawn; one live row per exam and applicant. A withdrawn candidate may be registered
-- again (founder, A-35 c): the same row goes back to registered and keeps its roll number. Applications that are
-- rejected or withdrawn (ADM-06) cannot be registered (A-35 b, checked by the API). Attendance (ATT-02), marks and the
-- result (EXM-04) are added by those items.
-- Permissions exm.entrance_exam_registrations.* already exist (000007). Teachers manage candidates for the whole school
-- (A-35 a): the grants at the end of this file.

CREATE TABLE entrance_exam_roll_counters (
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    entrance_exam_id uuid NOT NULL,
    last_value       integer NOT NULL CHECK (last_value > 0),
    PRIMARY KEY (tenant_id, entrance_exam_id),
    FOREIGN KEY (tenant_id, entrance_exam_id) REFERENCES entrance_exams (tenant_id, id)
);
COMMENT ON TABLE entrance_exam_roll_counters IS 'Last roll number given in each entrance exam. Written only by entrance_exam_registrations_assign_roll().';
ALTER TABLE entrance_exam_roll_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_roll_counters_tenant ON entrance_exam_roll_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE entrance_exam_registrations (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    entrance_exam_id        uuid NOT NULL,
    student_registration_id uuid NOT NULL,
    roll_number             integer NOT NULL CHECK (roll_number > 0),
    status                  text NOT NULL DEFAULT 'registered' CHECK (status IN ('registered', 'withdrawn')),
    withdrawn_at            timestamptz,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    created_by              uuid,
    updated_by              uuid,
    deleted_at              timestamptz,
    FOREIGN KEY (tenant_id, entrance_exam_id)        REFERENCES entrance_exams (tenant_id, id),
    FOREIGN KEY (tenant_id, student_registration_id) REFERENCES student_registrations (tenant_id, id),
    UNIQUE (tenant_id, id),
    CHECK ((status = 'withdrawn') = (withdrawn_at IS NOT NULL))
);
COMMENT ON TABLE entrance_exam_registrations IS 'An applicant registered for an entrance exam, with a roll number given by the database (EXM-09).';
-- roll numbers are never reused, so this index covers deleted rows too
CREATE UNIQUE INDEX entrance_exam_registrations_roll_uq ON entrance_exam_registrations (tenant_id, entrance_exam_id, roll_number);
-- an applicant is a candidate for an exam at most once (a withdrawn row still counts; registering again reuses it)
CREATE UNIQUE INDEX entrance_exam_registrations_applicant_uq ON entrance_exam_registrations (tenant_id, entrance_exam_id, student_registration_id) WHERE deleted_at IS NULL;
CREATE INDEX entrance_exam_registrations_applicant_idx ON entrance_exam_registrations (tenant_id, student_registration_id) WHERE deleted_at IS NULL;

CREATE FUNCTION entrance_exam_registrations_assign_roll() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n integer;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        -- the exam, the applicant and the roll number never change, also when a withdrawn candidate is registered again
        NEW.roll_number := OLD.roll_number;
        NEW.entrance_exam_id := OLD.entrance_exam_id;
        NEW.student_registration_id := OLD.student_registration_id;
        RETURN NEW;
    END IF;
    -- the upsert takes a row lock held until the creating transaction ends: concurrent creates take turns
    INSERT INTO entrance_exam_roll_counters (tenant_id, entrance_exam_id, last_value) VALUES (NEW.tenant_id, NEW.entrance_exam_id, 1)
    ON CONFLICT (tenant_id, entrance_exam_id) DO UPDATE SET last_value = entrance_exam_roll_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.roll_number := n;
    RETURN NEW;
END;
$$;
CREATE TRIGGER entrance_exam_registrations_assign_roll BEFORE INSERT OR UPDATE ON entrance_exam_registrations FOR EACH ROW EXECUTE FUNCTION entrance_exam_registrations_assign_roll();
CREATE TRIGGER entrance_exam_registrations_updated_at BEFORE UPDATE ON entrance_exam_registrations FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE entrance_exam_registrations ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_registrations_tenant ON entrance_exam_registrations USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Teachers register and withdraw entrance exam candidates for the whole school (founder, A-35 a). Applicants have no
-- class section, so the teacher's exm.*.* class-section grant cannot reach them; these tenant-wide grants cover this
-- resource only and widen no other exm resource. Reads stay audited. Templates (new institutes) and the unedited copies
-- of the teacher role in existing institutes. Migration 000082 already gave the teacher these three codes at class_section
-- scope (it expanded exm.*.*), so the grants are upserted to tenant scope; DO NOTHING would keep the narrower scope.
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('teacher', 'exm.entrance_exam_registrations.view',   'tenant'),
    ('teacher', 'exm.entrance_exam_registrations.create', 'tenant'),
    ('teacher', 'exm.entrance_exam_registrations.edit',   'tenant')
ON CONFLICT (template_code, permission_code) DO UPDATE SET scope = EXCLUDED.scope;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, tp.permission_code, tp.scope
FROM roles r
JOIN role_template_permissions tp ON tp.template_code = r.template_code
 AND tp.permission_code IN ('exm.entrance_exam_registrations.view', 'exm.entrance_exam_registrations.create', 'exm.entrance_exam_registrations.edit')
 AND tp.scope = 'tenant'
WHERE r.template_code = 'teacher' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT (role_id, permission_code) DO UPDATE SET scope = EXCLUDED.scope;
