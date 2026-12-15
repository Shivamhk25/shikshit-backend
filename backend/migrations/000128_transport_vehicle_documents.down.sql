DROP TABLE IF EXISTS transport_vehicle_reminders;
ALTER TABLE transport_vehicles
    DROP COLUMN IF EXISTS fitness_expires_on,
    DROP COLUMN IF EXISTS permit_expires_on,
    DROP COLUMN IF EXISTS insurance_expires_on,
    DROP COLUMN IF EXISTS puc_expires_on;
