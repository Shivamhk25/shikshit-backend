-- Student absence reports (ATT-04): a parent or teacher tells the school a student will be, or was, away for some days.
-- Reports are numbered by the database, ABS-000001 per institute, with the same counter pattern as enquiries (000031).
-- The reason can be about health, so a report is personal data of a child: every list and read is audited and a
-- class-section grant only shows the students of its own sections. Permissions att.student_absences.* exist (000007).

CREATE TABLE student_absence_report_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value bigint NOT NULL CHECK (last_value > 0)
);
COMMENT ON TABLE student_absence_report_counters IS 'Last automatic report number given in each institute. Written only by student_absence_reports_assign_code().';
ALTER TABLE student_absence_report_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_absence_report_counters_tenant ON student_absence_report_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE student_absence_reports (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code             text NOT NULL,
    student_id       uuid NOT NULL,
    reason           text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    first_day_away   date NOT NULL,
    last_day_away    date NOT NULL,
    excuse_requested boolean NOT NULL DEFAULT false,
    stage            text NOT NULL DEFAULT 'reported' CHECK (stage IN ('reported', 'excused', 'not_excused')),
    reported_by      text CHECK (reported_by IS NULL OR length(reported_by) <= 100),
    note             text CHECK (note IS NULL OR length(note) <= 1000),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT student_absence_reports_days_ck CHECK (last_day_away >= first_day_away)
);
COMMENT ON TABLE student_absence_reports IS 'A report that a student is or was away for some days (ATT-04). Numbered ABS-000001 by the database. Personal data of a child.';
CREATE UNIQUE INDEX student_absence_reports_code_uq ON student_absence_reports (tenant_id, lower(code));
CREATE INDEX student_absence_reports_student_idx ON student_absence_reports (tenant_id, student_id, first_day_away DESC) WHERE deleted_at IS NULL;
CREATE INDEX student_absence_reports_first_idx ON student_absence_reports (tenant_id, first_day_away DESC) WHERE deleted_at IS NULL;

CREATE FUNCTION student_absence_reports_assign_code() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
BEGIN
    -- the upsert takes a row lock held until the creating transaction ends: concurrent creates take turns
    INSERT INTO student_absence_report_counters (tenant_id, last_value) VALUES (NEW.tenant_id, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = student_absence_report_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.code := 'ABS-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER student_absence_reports_assign_code BEFORE INSERT ON student_absence_reports FOR EACH ROW EXECUTE FUNCTION student_absence_reports_assign_code();
CREATE TRIGGER student_absence_reports_updated_at BEFORE UPDATE ON student_absence_reports FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE student_absence_reports ENABLE ROW LEVEL SECURITY;
CREATE POLICY student_absence_reports_tenant ON student_absence_reports USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
