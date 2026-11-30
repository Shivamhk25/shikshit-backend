-- Transport fee "applies to" (founder): besides all, new and existing students, a rate can apply to students who use
-- transport, to one route, to one stop, or to chosen students. Routes and stops come with the transport module (TRN);
-- until then a route or stop is named in applies_to_ref. Chosen students are listed in transport_fee_rate_students.
-- Rates are still reference data: linking them to students' bills waits for TRN.
ALTER TABLE transport_fee_rates DROP CONSTRAINT transport_fee_rates_applies_to_check;
ALTER TABLE transport_fee_rates ADD CONSTRAINT transport_fee_rates_applies_to_check
    CHECK (applies_to IN ('all', 'new_students', 'existing_students', 'transport_users', 'route', 'stop', 'chosen_students'));
ALTER TABLE transport_fee_rates ADD COLUMN applies_to_ref text CHECK (applies_to_ref IS NULL OR length(btrim(applies_to_ref)) BETWEEN 1 AND 100);
ALTER TABLE transport_fee_rates ADD CONSTRAINT transport_fee_rates_ref_ck CHECK ((applies_to IN ('route', 'stop')) = (applies_to_ref IS NOT NULL));
COMMENT ON COLUMN transport_fee_rates.applies_to_ref IS 'The route or stop name when applies_to is route or stop (until the transport module has routes).';

CREATE TABLE transport_fee_rate_students (
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    rate_id    uuid NOT NULL,
    student_id uuid NOT NULL,
    PRIMARY KEY (tenant_id, rate_id, student_id),
    FOREIGN KEY (tenant_id, rate_id)    REFERENCES transport_fee_rates (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id)
);
COMMENT ON TABLE transport_fee_rate_students IS 'The students a transport fee rate applies to when applies_to is chosen_students.';
ALTER TABLE transport_fee_rate_students ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_fee_rate_students_tenant ON transport_fee_rate_students USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
