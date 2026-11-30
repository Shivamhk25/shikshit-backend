-- Second-person approval for money going back and for parents' declarations (founder: an Accountant other than the one
-- who asked approves). The approval engine (FND-20) runs the decision; these columns and rules keep the records honest.
--
-- Refunds and cancellations (FEE-16) are now requested first. Only an approved one changes money: dues, the ledger,
-- payments and insights count approved rows only. A requested one still blocks a second cancellation and counts
-- against what may be refunded, so two open requests cannot give back more than was paid. Rows before this migration
-- were given at once, so they are approved.
ALTER TABLE fee_refunds
    ADD COLUMN status     text NOT NULL DEFAULT 'approved' CHECK (status IN ('requested', 'approved', 'rejected', 'cancelled')),
    ADD COLUMN decided_at timestamptz,
    ADD COLUMN decided_by uuid;
ALTER TABLE fee_refunds ALTER COLUMN status SET DEFAULT 'requested';
COMMENT ON COLUMN fee_refunds.status IS 'requested: waiting for approval; approved: money given back; rejected or cancelled (withdrawn): no effect.';

DROP INDEX fee_refunds_one_cancellation_uq;
CREATE UNIQUE INDEX fee_refunds_one_cancellation_uq ON fee_refunds (tenant_id, receipt_id) WHERE kind = 'cancellation' AND status IN ('requested', 'approved');

-- what was asked never changes; only a requested row may be decided, once
DROP TRIGGER fee_refunds_append_only ON fee_refunds;
CREATE FUNCTION fee_refunds_decide_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'requested' OR NEW.status NOT IN ('approved', 'rejected', 'cancelled')
       OR to_jsonb(NEW) - 'status' - 'decided_at' - 'decided_by' IS DISTINCT FROM to_jsonb(OLD) - 'status' - 'decided_at' - 'decided_by' THEN
        RAISE EXCEPTION 'a refund is decided once and what was asked cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER fee_refunds_decide_once BEFORE UPDATE ON fee_refunds FOR EACH ROW EXECUTE FUNCTION fee_refunds_decide_once();

-- Payment declarations (FEE-06): accepting one now sends it for approval (awaiting_approval); the approver's yes posts
-- the receipt, a no sends it back to awaiting_review. sent_by is the accountant who sent it.
ALTER TABLE fee_payment_declarations
    ADD COLUMN sent_by uuid,
    ADD COLUMN sent_at timestamptz;
ALTER TABLE fee_payment_declarations DROP CONSTRAINT fee_payment_declarations_status_check;
ALTER TABLE fee_payment_declarations ADD CONSTRAINT fee_payment_declarations_status_check CHECK (status IN ('awaiting_review', 'awaiting_approval', 'accepted', 'rejected'));
ALTER TABLE fee_payment_declarations DROP CONSTRAINT fee_payment_declarations_decided_ck;
ALTER TABLE fee_payment_declarations ADD CONSTRAINT fee_payment_declarations_decided_ck CHECK ((status IN ('awaiting_review', 'awaiting_approval')) = (decided_at IS NULL));
DROP INDEX fee_payment_declarations_one_waiting_uq;
CREATE UNIQUE INDEX fee_payment_declarations_one_waiting_uq ON fee_payment_declarations (tenant_id, student_id, schedule_id) WHERE status IN ('awaiting_review', 'awaiting_approval');

CREATE OR REPLACE FUNCTION fee_payment_declarations_decide_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT ((OLD.status = 'awaiting_review' AND NEW.status IN ('awaiting_approval', 'rejected'))
            OR (OLD.status = 'awaiting_approval' AND NEW.status IN ('awaiting_review', 'accepted')))
       OR (NEW.ack_no, NEW.student_id, NEW.schedule_id, NEW.amount, NEW.paid_on, NEW.method, NEW.reference, NEW.note, NEW.declared_by, NEW.created_at)
          IS DISTINCT FROM (OLD.ack_no, OLD.student_id, OLD.schedule_id, OLD.amount, OLD.paid_on, OLD.method, OLD.reference, OLD.note, OLD.declared_by, OLD.created_at) THEN
        RAISE EXCEPTION 'a payment declaration is decided once and what was declared cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
