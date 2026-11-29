-- Payment refunds (FEE-16): money given back against a counter receipt (FEE-01). Two kinds:
--   cancellation  voids the whole receipt (entered by mistake, cheque bounced): what it paid is owed again;
--   refund        returns money on refundable fee types (a caution deposit when a student leaves): the fee stays
--                 settled, so nothing becomes owed again. Late fees are never refunded.
-- Numbered RFD-<year>-NNNNNN per academic year of the receipt, never reused. Append-only like receipts: a refund given
-- in error is not edited (the API has no edit or delete). Every refund carries an Idempotency-Key. Permissions fee.payment_refunds.* (000007).

CREATE TABLE fee_refund_counters (
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year_id    uuid NOT NULL,
    last_value bigint NOT NULL CHECK (last_value > 0),
    PRIMARY KEY (tenant_id, year_id)
);
COMMENT ON TABLE fee_refund_counters IS 'Last refund number given per institute and academic year. Written only by fee_refunds_assign_number().';
ALTER TABLE fee_refund_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_refund_counters_tenant ON fee_refund_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE fee_refunds (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    receipt_id      uuid NOT NULL,
    year_id         uuid NOT NULL,
    student_id      uuid NOT NULL,
    refund_no       text NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('refund', 'cancellation')),
    amount          bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    refunded_on     date NOT NULL,
    method          text NOT NULL CHECK (method IN ('cash', 'upi', 'card', 'cheque', 'bank_transfer')),
    reference       text CHECK (reference IS NULL OR length(reference) <= 100),
    reason          text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    refunded_by     uuid,
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 8 AND 128),
    request_hash    text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, receipt_id) REFERENCES fee_receipts (tenant_id, id),
    FOREIGN KEY (tenant_id, year_id)    REFERENCES academic_years (tenant_id, id),
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT fee_refunds_key_uq UNIQUE (tenant_id, idempotency_key),
    CONSTRAINT fee_refunds_number_uq UNIQUE (tenant_id, refund_no),
    CONSTRAINT fee_refunds_reference_ck CHECK (method NOT IN ('cheque', 'bank_transfer') OR reference IS NOT NULL)
);
COMMENT ON TABLE fee_refunds IS 'Money given back against a receipt (FEE-16): a cancellation of the whole receipt or a refund of refundable fees. Append-only.';
CREATE INDEX fee_refunds_receipt_idx ON fee_refunds (tenant_id, receipt_id);
CREATE INDEX fee_refunds_student_idx ON fee_refunds (tenant_id, student_id);
-- a receipt is cancelled at most once
CREATE UNIQUE INDEX fee_refunds_one_cancellation_uq ON fee_refunds (tenant_id, receipt_id) WHERE kind = 'cancellation';

CREATE TABLE fee_refund_lines (
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    refund_id   uuid NOT NULL,
    fee_type_id uuid NOT NULL,
    amount      bigint NOT NULL CHECK (amount > 0),
    PRIMARY KEY (tenant_id, refund_id, fee_type_id),
    FOREIGN KEY (tenant_id, refund_id)   REFERENCES fee_refunds (tenant_id, id),
    FOREIGN KEY (tenant_id, fee_type_id) REFERENCES fee_types (tenant_id, id)
);
COMMENT ON TABLE fee_refund_lines IS 'Which fee heads a refund (kind refund) gave money back on. Append-only.';

CREATE FUNCTION fee_refunds_assign_number() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
    y text;
BEGIN
    SELECT to_char(start_date, 'YYYY') INTO y FROM academic_years WHERE tenant_id = NEW.tenant_id AND id = NEW.year_id;
    INSERT INTO fee_refund_counters (tenant_id, year_id, last_value) VALUES (NEW.tenant_id, NEW.year_id, 1)
    ON CONFLICT (tenant_id, year_id) DO UPDATE SET last_value = fee_refund_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.refund_no := 'RFD-' || y || '-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER fee_refunds_assign_number BEFORE INSERT ON fee_refunds FOR EACH ROW EXECUTE FUNCTION fee_refunds_assign_number();
CREATE TRIGGER fee_refunds_append_only BEFORE UPDATE ON fee_refunds FOR EACH ROW EXECUTE FUNCTION fee_receipts_append_only();
CREATE TRIGGER fee_refund_lines_append_only BEFORE UPDATE ON fee_refund_lines FOR EACH ROW EXECUTE FUNCTION fee_receipts_append_only();

ALTER TABLE fee_refunds ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_refunds_tenant ON fee_refunds USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
ALTER TABLE fee_refund_lines ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_refund_lines_tenant ON fee_refund_lines USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
