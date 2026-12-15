-- Staff type of a staff account (ACA-19, founder answer 2026-11-30): teaching or non-teaching staff, or NULL while the
-- school has not said. A duty type for teaching staff accepts a teaching or not-yet-typed person, one for non-teaching
-- staff a non-teaching or not-yet-typed person. Only meaningful for staff accounts: the API refuses it on an account
-- linked to a student or guardian. Number 000096 was reserved for this change (claim ACA-DUTY2), so it follows other
-- branches' numbers rather than the last number on this stack.

ALTER TABLE users ADD COLUMN staff_type text CHECK (staff_type IN ('teaching', 'non_teaching'));
COMMENT ON COLUMN users.staff_type IS 'Teaching or non-teaching staff; NULL = not set yet (ACA-19 duty matching).';
