-- Payment declarations (FEE-06): a parent tells the school they paid a fee outside the counter (a bank transfer, UPI
-- or a cheque deposited), with the reference. Fee staff review it: accepting posts a normal receipt (FEE-01) for the
-- declared amount and day, so dues and registers include it; rejecting records why. The parent is told either way.
-- Numbered ACK-NNNNNN per institute (the acknowledgement the parent quotes). At most one declaration per student and
-- schedule waits for review at a time. Permissions fee.payment_declarations.* exist (000007).

-- receipts can now also come from a declaration (bank transfer) or an online gateway payment (FEE-04)
ALTER TABLE fee_receipts DROP CONSTRAINT fee_receipts_method_check;
ALTER TABLE fee_receipts ADD CONSTRAINT fee_receipts_method_check CHECK (method IN ('cash', 'card', 'upi', 'cheque', 'bank_transfer', 'online'));

CREATE TABLE fee_declaration_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value bigint NOT NULL CHECK (last_value > 0)
);
ALTER TABLE fee_declaration_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_declaration_counters_tenant ON fee_declaration_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE fee_payment_declarations (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    ack_no        text NOT NULL,
    student_id    uuid NOT NULL,
    schedule_id   uuid NOT NULL,
    amount        bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    paid_on       date NOT NULL,
    method        text NOT NULL CHECK (method IN ('bank_transfer', 'upi', 'cheque')),
    reference     text NOT NULL CHECK (length(btrim(reference)) BETWEEN 1 AND 100),
    note          text CHECK (note IS NULL OR length(note) <= 500),
    declared_by   uuid NOT NULL,
    status        text NOT NULL DEFAULT 'awaiting_review' CHECK (status IN ('awaiting_review', 'accepted', 'rejected')),
    decided_by    uuid,
    decided_at    timestamptz,
    decision_note text CHECK (decision_note IS NULL OR length(decision_note) <= 500),
    receipt_id    uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, student_id)  REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, schedule_id) REFERENCES fee_schedules (tenant_id, id),
    FOREIGN KEY (tenant_id, receipt_id)  REFERENCES fee_receipts (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT fee_payment_declarations_ack_uq UNIQUE (tenant_id, ack_no),
    CONSTRAINT fee_payment_declarations_decided_ck CHECK ((status = 'awaiting_review') = (decided_at IS NULL)),
    CONSTRAINT fee_payment_declarations_accepted_ck CHECK ((status = 'accepted') = (receipt_id IS NOT NULL)),
    CONSTRAINT fee_payment_declarations_rejected_ck CHECK (status <> 'rejected' OR decision_note IS NOT NULL)
);
COMMENT ON TABLE fee_payment_declarations IS 'A parent''s word that they paid outside the counter, reviewed by fee staff (FEE-06).';
CREATE UNIQUE INDEX fee_payment_declarations_one_waiting_uq ON fee_payment_declarations (tenant_id, student_id, schedule_id) WHERE status = 'awaiting_review';
CREATE INDEX fee_payment_declarations_status_idx ON fee_payment_declarations (tenant_id, status, created_at);

CREATE FUNCTION fee_payment_declarations_assign_ack() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
BEGIN
    INSERT INTO fee_declaration_counters (tenant_id, last_value) VALUES (NEW.tenant_id, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = fee_declaration_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.ack_no := 'ACK-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
CREATE TRIGGER fee_payment_declarations_assign_ack BEFORE INSERT ON fee_payment_declarations FOR EACH ROW EXECUTE FUNCTION fee_payment_declarations_assign_ack();

-- a decision is final: only awaiting_review may change, and what the parent declared never does
CREATE FUNCTION fee_payment_declarations_decide_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'awaiting_review'
       OR (NEW.ack_no, NEW.student_id, NEW.schedule_id, NEW.amount, NEW.paid_on, NEW.method, NEW.reference, NEW.note, NEW.declared_by, NEW.created_at)
          IS DISTINCT FROM (OLD.ack_no, OLD.student_id, OLD.schedule_id, OLD.amount, OLD.paid_on, OLD.method, OLD.reference, OLD.note, OLD.declared_by, OLD.created_at) THEN
        RAISE EXCEPTION 'a payment declaration is decided once and what was declared cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER fee_payment_declarations_decide_once BEFORE UPDATE ON fee_payment_declarations FOR EACH ROW EXECUTE FUNCTION fee_payment_declarations_decide_once();

ALTER TABLE fee_payment_declarations ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_payment_declarations_tenant ON fee_payment_declarations USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
