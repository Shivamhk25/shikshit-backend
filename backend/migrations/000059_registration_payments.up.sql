-- Registration payments (FEE-02): the fee taken for an admission registration (the application fee), before the child
-- is a student. Numbered REG-<year>-NNNNNN per academic year of the registration. A registration has at most one paid
-- payment. A payment cannot be edited; a mistake is undone by cancelling it (status cancelled, with who, when and why),
-- after which a new one may be taken. Every payment carries an Idempotency-Key. Permissions fee.registration_payments.*.
CREATE TABLE registration_payment_counters (
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year_id    uuid NOT NULL,
    last_value bigint NOT NULL CHECK (last_value > 0),
    PRIMARY KEY (tenant_id, year_id)
);
ALTER TABLE registration_payment_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY registration_payment_counters_tenant ON registration_payment_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE registration_payments (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    registration_id uuid NOT NULL,
    year_id         uuid NOT NULL,
    receipt_no      text NOT NULL,
    amount          bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    method          text NOT NULL CHECK (method IN ('cash', 'card', 'upi', 'cheque', 'bank_transfer')),
    reference       text CHECK (reference IS NULL OR length(reference) <= 100),
    paid_on         date NOT NULL,
    note            text CHECK (note IS NULL OR length(note) <= 500),
    collected_by    uuid,
    status          text NOT NULL DEFAULT 'paid' CHECK (status IN ('paid', 'cancelled')),
    cancelled_at    timestamptz,
    cancelled_by    uuid,
    cancel_reason   text CHECK (cancel_reason IS NULL OR length(cancel_reason) <= 500),
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 8 AND 128),
    request_hash    text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, registration_id) REFERENCES student_registrations (tenant_id, id),
    FOREIGN KEY (tenant_id, year_id)         REFERENCES academic_years (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT registration_payments_key_uq UNIQUE (tenant_id, idempotency_key),
    CONSTRAINT registration_payments_number_uq UNIQUE (tenant_id, receipt_no),
    CONSTRAINT registration_payments_reference_ck CHECK (method NOT IN ('cheque', 'bank_transfer') OR reference IS NOT NULL),
    CONSTRAINT registration_payments_cancel_ck CHECK ((status = 'cancelled') = (cancelled_at IS NOT NULL AND cancel_reason IS NOT NULL))
);
COMMENT ON TABLE registration_payments IS 'Fees taken for admission registrations (FEE-02). Only cancellation may change a row.';
CREATE UNIQUE INDEX registration_payments_one_paid_uq ON registration_payments (tenant_id, registration_id) WHERE status = 'paid';
CREATE INDEX registration_payments_registration_idx ON registration_payments (tenant_id, registration_id);

CREATE FUNCTION registration_payments_assign_number() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
    y text;
BEGIN
    SELECT to_char(start_date, 'YYYY') INTO y FROM academic_years WHERE tenant_id = NEW.tenant_id AND id = NEW.year_id;
    INSERT INTO registration_payment_counters (tenant_id, year_id, last_value) VALUES (NEW.tenant_id, NEW.year_id, 1)
    ON CONFLICT (tenant_id, year_id) DO UPDATE SET last_value = registration_payment_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.receipt_no := 'REG-' || y || '-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER registration_payments_assign_number BEFORE INSERT ON registration_payments FOR EACH ROW EXECUTE FUNCTION registration_payments_assign_number();

-- only paid -> cancelled, touching nothing but the cancellation columns
CREATE FUNCTION registration_payments_only_cancel() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'paid' OR NEW.status <> 'cancelled'
       OR (NEW.registration_id, NEW.year_id, NEW.receipt_no, NEW.amount, NEW.method, NEW.reference, NEW.paid_on, NEW.note, NEW.collected_by, NEW.idempotency_key, NEW.request_hash, NEW.created_at)
          IS DISTINCT FROM (OLD.registration_id, OLD.year_id, OLD.receipt_no, OLD.amount, OLD.method, OLD.reference, OLD.paid_on, OLD.note, OLD.collected_by, OLD.idempotency_key, OLD.request_hash, OLD.created_at) THEN
        RAISE EXCEPTION 'a registration payment can only be cancelled' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER registration_payments_only_cancel BEFORE UPDATE ON registration_payments FOR EACH ROW EXECUTE FUNCTION registration_payments_only_cancel();

ALTER TABLE registration_payments ENABLE ROW LEVEL SECURITY;
CREATE POLICY registration_payments_tenant ON registration_payments USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
