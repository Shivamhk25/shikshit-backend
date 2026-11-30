-- Online fee payments through a payment gateway (FEE-04). A parent starts a payment for a child's fee schedule; the
-- school's row (reference GW-...) is pending until the gateway says it was paid or failed. "Check again" asks the
-- gateway and, once paid, posts a normal receipt (FEE-01, method online) so dues include it. A paid payment that can
-- no longer be posted (the fee was paid meanwhile at the counter) keeps a review note for a refund. The real gateway
-- is chosen later (D8); until then the sandbox adapter is used. Permissions fee.payment_gateway_status.* (000007).
CREATE TABLE fee_gateway_payments (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    ref             text NOT NULL CHECK (ref ~ '^GW-[0-9A-F]{16}$'),
    provider        text NOT NULL CHECK (length(provider) BETWEEN 1 AND 30),
    student_id      uuid NOT NULL,
    schedule_id     uuid NOT NULL,
    amount          bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid', 'failed')),
    checkout_url    text CHECK (checkout_url IS NULL OR length(checkout_url) <= 500),
    failure_reason  text CHECK (failure_reason IS NULL OR length(failure_reason) <= 500),
    review_note     text CHECK (review_note IS NULL OR length(review_note) <= 500),
    paid_at         timestamptz,
    checked_at      timestamptz,
    receipt_id      uuid,
    initiated_by    uuid NOT NULL,
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 8 AND 128),
    request_hash    text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, student_id)  REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, schedule_id) REFERENCES fee_schedules (tenant_id, id),
    FOREIGN KEY (tenant_id, receipt_id)  REFERENCES fee_receipts (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT fee_gateway_payments_ref_uq UNIQUE (tenant_id, ref),
    CONSTRAINT fee_gateway_payments_key_uq UNIQUE (tenant_id, idempotency_key),
    CONSTRAINT fee_gateway_payments_receipt_ck CHECK (receipt_id IS NULL OR status = 'paid'),
    CONSTRAINT fee_gateway_payments_paid_ck CHECK ((status = 'paid') = (paid_at IS NOT NULL))
);
COMMENT ON TABLE fee_gateway_payments IS 'Online fee payments through a gateway and what the gateway last said (FEE-04).';
CREATE INDEX fee_gateway_payments_status_idx ON fee_gateway_payments (tenant_id, status, created_at);
CREATE TRIGGER fee_gateway_payments_updated_at BEFORE UPDATE ON fee_gateway_payments FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- what was asked for never changes; paid stays paid; a receipt, once set, stays
CREATE FUNCTION fee_gateway_payments_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.ref, NEW.provider, NEW.student_id, NEW.schedule_id, NEW.amount, NEW.initiated_by, NEW.idempotency_key, NEW.request_hash, NEW.created_at)
          IS DISTINCT FROM (OLD.ref, OLD.provider, OLD.student_id, OLD.schedule_id, OLD.amount, OLD.initiated_by, OLD.idempotency_key, OLD.request_hash, OLD.created_at)
       OR (OLD.status = 'paid' AND NEW.status <> 'paid')
       OR (OLD.receipt_id IS NOT NULL AND NEW.receipt_id IS DISTINCT FROM OLD.receipt_id) THEN
        RAISE EXCEPTION 'a gateway payment''s request, a paid status and its receipt cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER fee_gateway_payments_guard BEFORE UPDATE ON fee_gateway_payments FOR EACH ROW EXECUTE FUNCTION fee_gateway_payments_guard();

ALTER TABLE fee_gateway_payments ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_gateway_payments_tenant ON fee_gateway_payments USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
