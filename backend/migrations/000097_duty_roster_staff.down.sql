DROP INDEX IF EXISTS duty_assignments_roster_idx;
DROP INDEX IF EXISTS duty_assignments_roster_day_staff_uq;
ALTER TABLE duty_assignments DROP COLUMN IF EXISTS edited_by_hand, DROP COLUMN IF EXISTS roster_id;
DROP TABLE IF EXISTS duty_roster_staff;
