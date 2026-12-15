-- Entrance exams (EXM-03): an admission test for applicants to an academic year, on one day, at one centre, between a
-- start and an end time. Marks are whole numbers: passing marks lie between 0 and the maximum. The exam date is not
-- tied to the year's dates, because schools test applicants before the year they are admitted to begins. Which
-- classes take the exam is EXM-08; candidates (EXM-09) and results (EXM-04) come later. The table holds no
-- personal data: applicants are linked to an exam only by those later items.
-- Exams are numbered by the database, EEX-000001 per institute, with the same counter pattern as attendance
-- registers (000047): the number is taken inside the creating transaction and never reused.
-- Permissions exm.entrance_exams.* already exist (000007); Principal and Teacher manage and the Registrar reads through
-- the default exm wildcards (000006).

CREATE TABLE entrance_exam_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value bigint NOT NULL CHECK (last_value > 0)
);
COMMENT ON TABLE entrance_exam_counters IS 'Last automatic entrance exam number given in each institute. Written only by entrance_exams_assign_code().';
ALTER TABLE entrance_exam_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_counters_tenant ON entrance_exam_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE entrance_exams (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code          text NOT NULL,
    year_id       uuid NOT NULL,
    title         text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 150),
    exam_date     date NOT NULL,
    exam_centre   text CHECK (exam_centre IS NULL OR length(exam_centre) <= 200),
    start_time    time NOT NULL,
    end_time      time NOT NULL,
    max_marks     integer NOT NULL CHECK (max_marks BETWEEN 1 AND 1000),
    passing_marks integer NOT NULL CHECK (passing_marks >= 0),
    instructions  text CHECK (instructions IS NULL OR length(instructions) <= 2000),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    FOREIGN KEY (tenant_id, year_id) REFERENCES academic_years (tenant_id, id),
    UNIQUE (tenant_id, id),
    CHECK (passing_marks <= max_marks),
    CHECK (end_time > start_time)
);
COMMENT ON TABLE entrance_exams IS 'An admission test for applicants to an academic year (EXM-03). Numbered EEX-000001 by the database.';
-- numbers are never reused, so this index covers deleted rows too
CREATE UNIQUE INDEX entrance_exams_code_uq ON entrance_exams (tenant_id, lower(code));
CREATE INDEX entrance_exams_year_date_idx ON entrance_exams (tenant_id, year_id, exam_date) WHERE deleted_at IS NULL;

CREATE FUNCTION entrance_exams_assign_code() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
BEGIN
    -- the upsert takes a row lock held until the creating transaction ends: concurrent creates take turns
    INSERT INTO entrance_exam_counters (tenant_id, last_value) VALUES (NEW.tenant_id, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = entrance_exam_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.code := 'EEX-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER entrance_exams_assign_code BEFORE INSERT ON entrance_exams FOR EACH ROW EXECUTE FUNCTION entrance_exams_assign_code();
CREATE TRIGGER entrance_exams_updated_at BEFORE UPDATE ON entrance_exams FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE entrance_exams ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exams_tenant ON entrance_exams USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
