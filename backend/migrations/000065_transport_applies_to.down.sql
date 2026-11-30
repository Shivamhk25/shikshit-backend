DROP TABLE transport_fee_rate_students;
ALTER TABLE transport_fee_rates DROP CONSTRAINT transport_fee_rates_ref_ck;
ALTER TABLE transport_fee_rates DROP COLUMN applies_to_ref;
UPDATE transport_fee_rates SET applies_to = 'all' WHERE applies_to NOT IN ('all', 'new_students', 'existing_students');
ALTER TABLE transport_fee_rates DROP CONSTRAINT transport_fee_rates_applies_to_check;
ALTER TABLE transport_fee_rates ADD CONSTRAINT transport_fee_rates_applies_to_check CHECK (applies_to IN ('all', 'new_students', 'existing_students'));
