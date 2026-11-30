DROP TABLE IF EXISTS fee_payment_declarations;
DROP FUNCTION IF EXISTS fee_payment_declarations_decide_once();
DROP FUNCTION IF EXISTS fee_payment_declarations_assign_ack();
DROP TABLE IF EXISTS fee_declaration_counters;
ALTER TABLE fee_receipts DROP CONSTRAINT fee_receipts_method_check;
ALTER TABLE fee_receipts ADD CONSTRAINT fee_receipts_method_check CHECK (method IN ('cash', 'card', 'upi', 'cheque'));
