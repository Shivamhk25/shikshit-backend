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
ALTER TABLE fee_payment_declarations DROP CONSTRAINT fee_payment_declarations_proposed_reason_ck;
ALTER TABLE fee_payment_declarations DROP CONSTRAINT fee_payment_declarations_proposed_ck;
ALTER TABLE fee_payment_declarations DROP COLUMN proposed_reason, DROP COLUMN proposed;
DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'principal'
  AND rp.permission_code IN ('iam.institute_settings.view', 'iam.institute_settings.manage');
DELETE FROM role_template_permissions WHERE template_code = 'principal' AND permission_code IN ('iam.institute_settings.view', 'iam.institute_settings.manage');
