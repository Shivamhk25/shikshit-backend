-- Vehicle document expiries (A-32 c): the last valid day of the fitness certificate, the permit, the insurance and the
-- pollution-under-control (PUC) certificate, each optional. A document is expired after its date and "expires soon"
-- from 30 days before it (India time). The Transport managers are reminded 30 days before, 7 days before and on the
-- day, once each: transport_vehicle_reminders records what was sent, keyed by the expiry date, so a renewed document
-- (a new date) is reminded again.
ALTER TABLE transport_vehicles
    ADD COLUMN fitness_expires_on   date,
    ADD COLUMN permit_expires_on    date,
    ADD COLUMN insurance_expires_on date,
    ADD COLUMN puc_expires_on       date;
COMMENT ON COLUMN transport_vehicles.fitness_expires_on IS 'Last valid day of the fitness certificate (A-32).';
COMMENT ON COLUMN transport_vehicles.permit_expires_on IS 'Last valid day of the permit (A-32).';
COMMENT ON COLUMN transport_vehicles.insurance_expires_on IS 'Last valid day of the insurance (A-32).';
COMMENT ON COLUMN transport_vehicles.puc_expires_on IS 'Last valid day of the PUC certificate (A-32).';

CREATE TABLE transport_vehicle_reminders (
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    vehicle_id uuid NOT NULL,
    document   text NOT NULL CHECK (document IN ('fitness', 'permit', 'insurance', 'puc')),
    expires_on date NOT NULL,
    stage      text NOT NULL CHECK (stage IN ('30_days', '7_days', 'on_the_day')),
    sent_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, vehicle_id, document, expires_on, stage),
    FOREIGN KEY (tenant_id, vehicle_id) REFERENCES transport_vehicles (tenant_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE transport_vehicle_reminders IS 'Document expiry reminders already sent to the Transport managers, once per vehicle, document, date and stage (A-32).';
ALTER TABLE transport_vehicle_reminders ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_vehicle_reminders_tenant ON transport_vehicle_reminders USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
