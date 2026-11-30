-- Fee collection (FEE-01): receipts posted at the counter and the fee heads each one paid. Money is paise (INR).
-- A receipt is numbered by the database per institute and academic year (RCT-2026-000001), never reused. Receipts and
-- their lines are append-only: a mistake is undone by a refund or cancellation (later items), not by editing.
-- Every post carries an Idempotency-Key: repeating it returns the first receipt instead of charging again.
-- Permissions fee.fee_collection.* exist (000007).

CREATE TABLE fee_receipt_counters (
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year_id    uuid NOT NULL,
    last_value bigint NOT NULL CHECK (last_value > 0),
    PRIMARY KEY (tenant_id, year_id)
);
COMMENT ON TABLE fee_receipt_counters IS 'Last receipt number given per institute and academic year. Written only by fee_receipts_assign_number().';
ALTER TABLE fee_receipt_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_receipt_counters_tenant ON fee_receipt_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE fee_receipts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year_id         uuid NOT NULL,
    schedule_id     uuid NOT NULL,
    student_id      uuid NOT NULL,
    receipt_no      text NOT NULL,
    method          text NOT NULL CHECK (method IN ('cash', 'card', 'upi', 'cheque')),
    reference       text CHECK (reference IS NULL OR length(reference) <= 100),
    paid_on         date NOT NULL,
    amount          bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    note            text CHECK (note IS NULL OR length(note) <= 500),
    collected_by    uuid,
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 8 AND 128),
    request_hash    text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, year_id)     REFERENCES academic_years (tenant_id, id),
    FOREIGN KEY (tenant_id, schedule_id) REFERENCES fee_schedules (tenant_id, id),
    FOREIGN KEY (tenant_id, student_id)  REFERENCES students (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT fee_receipts_key_uq UNIQUE (tenant_id, idempotency_key),
    CONSTRAINT fee_receipts_number_uq UNIQUE (tenant_id, receipt_no),
    CONSTRAINT fee_receipts_cheque_ck CHECK (method <> 'cheque' OR reference IS NOT NULL)
);
COMMENT ON TABLE fee_receipts IS 'A payment taken at the counter (FEE-01). Append-only; numbered RCT-<year>-NNNNNN per academic year.';
CREATE INDEX fee_receipts_student_idx ON fee_receipts (tenant_id, student_id, schedule_id);

CREATE TABLE fee_receipt_lines (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    receipt_id       uuid NOT NULL,
    kind             text NOT NULL CHECK (kind IN ('fee', 'late_fee')),
    fee_type_id      uuid,
    late_fee_rule_id uuid,
    amount           bigint NOT NULL CHECK (amount > 0),
    FOREIGN KEY (tenant_id, receipt_id)       REFERENCES fee_receipts (tenant_id, id),
    FOREIGN KEY (tenant_id, fee_type_id)      REFERENCES fee_types (tenant_id, id),
    FOREIGN KEY (tenant_id, late_fee_rule_id) REFERENCES late_fee_rules (tenant_id, id),
    CONSTRAINT fee_receipt_lines_kind_ck CHECK ((kind = 'fee') = (fee_type_id IS NOT NULL) AND (kind = 'late_fee') = (late_fee_rule_id IS NOT NULL))
);
COMMENT ON TABLE fee_receipt_lines IS 'How a receipt was split across fee heads and late fees (FEE-01). Append-only.';
CREATE INDEX fee_receipt_lines_receipt_idx ON fee_receipt_lines (tenant_id, receipt_id);

CREATE FUNCTION fee_receipts_assign_number() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
    y text;
BEGIN
    SELECT to_char(start_date, 'YYYY') INTO y FROM academic_years WHERE tenant_id = NEW.tenant_id AND id = NEW.year_id;
    -- the upsert takes a row lock held until the transaction ends: concurrent posts take turns
    INSERT INTO fee_receipt_counters (tenant_id, year_id, last_value) VALUES (NEW.tenant_id, NEW.year_id, 1)
    ON CONFLICT (tenant_id, year_id) DO UPDATE SET last_value = fee_receipt_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.receipt_no := 'RCT-' || y || '-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER fee_receipts_assign_number BEFORE INSERT ON fee_receipts FOR EACH ROW EXECUTE FUNCTION fee_receipts_assign_number();

CREATE FUNCTION fee_receipts_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'fee receipts and their lines cannot be changed' USING ERRCODE = 'check_violation';
END;
$$;
CREATE TRIGGER fee_receipts_append_only BEFORE UPDATE ON fee_receipts FOR EACH ROW EXECUTE FUNCTION fee_receipts_append_only();
CREATE TRIGGER fee_receipt_lines_append_only BEFORE UPDATE ON fee_receipt_lines FOR EACH ROW EXECUTE FUNCTION fee_receipts_append_only();

ALTER TABLE fee_receipts ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_receipts_tenant ON fee_receipts USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
ALTER TABLE fee_receipt_lines ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_receipt_lines_tenant ON fee_receipt_lines USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
