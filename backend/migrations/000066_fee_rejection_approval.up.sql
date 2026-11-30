-- Founder answers:
--   * the Principal may also change school settings such as the election scope (iam.institute_settings.*);
--   * rejecting a parent's payment declaration needs a second Accountant's approval too, like accepting it. Staff
--     propose a decision (proposed: accept or reject, with the reason); the approver's yes carries it out, a no sends
--     the declaration back to awaiting_review with nothing proposed.
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('principal', 'iam.institute_settings.view',   'tenant'),
    ('principal', 'iam.institute_settings.manage', 'tenant')
ON CONFLICT DO NOTHING;
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, p.code, 'tenant'
FROM roles r CROSS JOIN (VALUES ('iam.institute_settings.view'), ('iam.institute_settings.manage')) AS p(code)
WHERE r.template_code = 'principal' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;

ALTER TABLE fee_payment_declarations
    ADD COLUMN proposed        text CHECK (proposed IN ('accept', 'reject')),
    ADD COLUMN proposed_reason text CHECK (proposed_reason IS NULL OR length(proposed_reason) <= 500);
COMMENT ON COLUMN fee_payment_declarations.proposed IS 'What staff asked the approver to do while awaiting_approval: accept or reject (with proposed_reason).';
UPDATE fee_payment_declarations SET proposed = 'accept' WHERE status = 'awaiting_approval';
ALTER TABLE fee_payment_declarations ADD CONSTRAINT fee_payment_declarations_proposed_ck CHECK ((status = 'awaiting_approval') = (proposed IS NOT NULL));
ALTER TABLE fee_payment_declarations ADD CONSTRAINT fee_payment_declarations_proposed_reason_ck CHECK (proposed IS DISTINCT FROM 'reject' OR proposed_reason IS NOT NULL);

-- a decision is made only through approval: review -> approval -> review, accepted or rejected
CREATE OR REPLACE FUNCTION fee_payment_declarations_decide_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT ((OLD.status = 'awaiting_review' AND NEW.status = 'awaiting_approval')
            OR (OLD.status = 'awaiting_approval' AND NEW.status IN ('awaiting_review', 'accepted', 'rejected')))
       OR (NEW.ack_no, NEW.student_id, NEW.schedule_id, NEW.amount, NEW.paid_on, NEW.method, NEW.reference, NEW.note, NEW.declared_by, NEW.created_at)
          IS DISTINCT FROM (OLD.ack_no, OLD.student_id, OLD.schedule_id, OLD.amount, OLD.paid_on, OLD.method, OLD.reference, OLD.note, OLD.declared_by, OLD.created_at) THEN
        RAISE EXCEPTION 'a payment declaration is decided once, through approval, and what was declared cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
