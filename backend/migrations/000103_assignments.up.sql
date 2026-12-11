-- Assignments (ASG-02): homework, classwork or a project a teacher sets for one class section in one subject.
-- The class section (a class_section_mappings row) fixes the academic year, the class and the section, and it is what a
-- teacher's class-section grant is checked against. Assignments are numbered by the database, ASG-000001 per institute,
-- with the counter pattern of enquiries (000031) and absence reports (000048). Permissions asg.assignments.* exist (000007).

CREATE TABLE assignment_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value bigint NOT NULL CHECK (last_value > 0)
);
COMMENT ON TABLE assignment_counters IS 'Last automatic assignment number given in each institute. Written only by assignments_assign_code().';
ALTER TABLE assignment_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY assignment_counters_tenant ON assignment_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE assignments (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code             text NOT NULL,
    class_section_id uuid NOT NULL,
    subject_id       uuid NOT NULL,
    teacher_id       uuid NOT NULL,
    title            text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
    assignment_type  text NOT NULL DEFAULT 'homework' CHECK (assignment_type IN ('homework', 'classwork', 'project', 'other')),
    instructions     text CHECK (instructions IS NULL OR length(instructions) <= 4000),
    assigned_on      date NOT NULL,
    due_on           date NOT NULL,
    max_score        numeric(7, 2) CHECK (max_score IS NULL OR max_score > 0),
    allow_late       boolean NOT NULL DEFAULT false,
    allow_changes    boolean NOT NULL DEFAULT false,
    lifecycle        text NOT NULL DEFAULT 'draft' CHECK (lifecycle IN ('draft', 'published', 'closed')),
    status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, class_section_id) REFERENCES class_section_mappings (tenant_id, id),
    FOREIGN KEY (tenant_id, subject_id)       REFERENCES subjects (tenant_id, id),
    FOREIGN KEY (tenant_id, teacher_id)       REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT assignments_due_ck CHECK (due_on >= assigned_on)
);
COMMENT ON TABLE assignments IS 'Homework, classwork or a project set for one class section in one subject (ASG-02). Numbered ASG-000001 by the database.';
CREATE UNIQUE INDEX assignments_code_uq ON assignments (tenant_id, lower(code));
CREATE INDEX assignments_section_idx ON assignments (tenant_id, class_section_id, due_on DESC) WHERE deleted_at IS NULL;
CREATE INDEX assignments_due_idx ON assignments (tenant_id, due_on DESC) WHERE deleted_at IS NULL;

CREATE FUNCTION assignments_assign_code() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
BEGIN
    -- the upsert takes a row lock held until the creating transaction ends: concurrent creates take turns
    INSERT INTO assignment_counters (tenant_id, last_value) VALUES (NEW.tenant_id, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = assignment_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.code := 'ASG-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER assignments_assign_code BEFORE INSERT ON assignments FOR EACH ROW EXECUTE FUNCTION assignments_assign_code();
CREATE TRIGGER assignments_updated_at BEFORE UPDATE ON assignments FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE assignments ENABLE ROW LEVEL SECURITY;
CREATE POLICY assignments_tenant ON assignments USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
