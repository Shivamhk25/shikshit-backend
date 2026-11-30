CREATE OR REPLACE FUNCTION fee_payment_declarations_decide_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'awaiting_review'
       OR (NEW.ack_no, NEW.student_id, NEW.schedule_id, NEW.amount, NEW.paid_on, NEW.method, NEW.reference, NEW.note, NEW.declared_by, NEW.created_at)
          IS DISTINCT FROM (OLD.ack_no, OLD.student_id, OLD.schedule_id, OLD.amount, OLD.paid_on, OLD.method, OLD.reference, OLD.note, OLD.declared_by, OLD.created_at) THEN
        RAISE EXCEPTION 'a payment declaration is decided once and what was declared cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
DROP INDEX fee_payment_declarations_one_waiting_uq;
CREATE UNIQUE INDEX fee_payment_declarations_one_waiting_uq ON fee_payment_declarations (tenant_id, student_id, schedule_id) WHERE status = 'awaiting_review';
ALTER TABLE fee_payment_declarations DROP CONSTRAINT fee_payment_declarations_decided_ck;
ALTER TABLE fee_payment_declarations ADD CONSTRAINT fee_payment_declarations_decided_ck CHECK ((status = 'awaiting_review') = (decided_at IS NULL));
ALTER TABLE fee_payment_declarations DROP CONSTRAINT fee_payment_declarations_status_check;
ALTER TABLE fee_payment_declarations ADD CONSTRAINT fee_payment_declarations_status_check CHECK (status IN ('awaiting_review', 'accepted', 'rejected'));
ALTER TABLE fee_payment_declarations DROP COLUMN sent_at, DROP COLUMN sent_by;

DROP TRIGGER fee_refunds_decide_once ON fee_refunds;
DROP FUNCTION fee_refunds_decide_once();
DROP INDEX fee_refunds_one_cancellation_uq;
CREATE UNIQUE INDEX fee_refunds_one_cancellation_uq ON fee_refunds (tenant_id, receipt_id) WHERE kind = 'cancellation';
ALTER TABLE fee_refunds DROP COLUMN decided_by, DROP COLUMN decided_at, DROP COLUMN status;
CREATE TRIGGER fee_refunds_append_only BEFORE UPDATE ON fee_refunds FOR EACH ROW EXECUTE FUNCTION fee_receipts_append_only();
