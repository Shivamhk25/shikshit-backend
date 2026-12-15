DROP TABLE IF EXISTS online_registrations;
DROP FUNCTION IF EXISTS online_registrations_before_write();
DROP FUNCTION IF EXISTS next_online_registration_reference(uuid);
DROP TABLE IF EXISTS online_registration_counters;
