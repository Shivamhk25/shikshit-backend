-- Examinations (EXM-02): one paper of one subject for one class section on one day, of an examination type, in an
-- academic term. The academic year is the term's year, and the class section must be mapped in that year. Marks are
-- whole numbers: passing marks lie between 0 and the maximum. Marks entry (EXM-01) and approval (EXM-06) come later.
-- Permissions exm.examinations.* already exist (000007). A teacher's class-section grant reaches only the
-- examinations of their class sections (the service narrows reads and checks writes).

CREATE TABLE examinations (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    title               text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 150),
    examination_type_id uuid NOT NULL,
    year_id             uuid NOT NULL,
    term_id             uuid NOT NULL,
    class_id            uuid NOT NULL,
    section_id          uuid NOT NULL,
    subject_id          uuid NOT NULL,
    teacher_id          uuid,
    exam_date           date NOT NULL,
    start_time          time,
    end_time            time,
    max_marks           integer NOT NULL CHECK (max_marks BETWEEN 1 AND 1000),
    passing_marks       integer NOT NULL CHECK (passing_marks >= 0),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    created_by          uuid,
    updated_by          uuid,
    deleted_at          timestamptz,
    FOREIGN KEY (tenant_id, examination_type_id) REFERENCES examination_types (tenant_id, id),
    FOREIGN KEY (tenant_id, year_id)             REFERENCES academic_years (tenant_id, id),
    FOREIGN KEY (tenant_id, term_id)             REFERENCES academic_terms (tenant_id, id),
    FOREIGN KEY (tenant_id, class_id)            REFERENCES classes (tenant_id, id),
    FOREIGN KEY (tenant_id, section_id)          REFERENCES sections (tenant_id, id),
    FOREIGN KEY (tenant_id, subject_id)          REFERENCES subjects (tenant_id, id),
    FOREIGN KEY (tenant_id, teacher_id)          REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id),
    CHECK (passing_marks <= max_marks),
    CHECK (end_time IS NULL OR (start_time IS NOT NULL AND end_time > start_time))
);
COMMENT ON TABLE examinations IS 'One examination paper: subject, class section, day, type and term (EXM-02).';
CREATE INDEX examinations_section_date_idx ON examinations (tenant_id, year_id, class_id, section_id, exam_date) WHERE deleted_at IS NULL;
CREATE INDEX examinations_type_idx ON examinations (tenant_id, examination_type_id) WHERE deleted_at IS NULL;
CREATE INDEX examinations_term_idx ON examinations (tenant_id, term_id) WHERE deleted_at IS NULL;
CREATE TRIGGER examinations_updated_at BEFORE UPDATE ON examinations FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE examinations ENABLE ROW LEVEL SECURITY;
CREATE POLICY examinations_tenant ON examinations USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- the academic year always follows the term, so the two can never disagree
CREATE FUNCTION examinations_set_year() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT t.year_id INTO NEW.year_id FROM academic_terms t WHERE t.tenant_id = NEW.tenant_id AND t.id = NEW.term_id;
    RETURN NEW;
END
$$;
CREATE TRIGGER examinations_set_year BEFORE INSERT OR UPDATE OF term_id ON examinations FOR EACH ROW EXECUTE FUNCTION examinations_set_year();
