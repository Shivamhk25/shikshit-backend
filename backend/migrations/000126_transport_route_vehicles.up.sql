-- Transport route vehicles (TRN-16): which vehicle runs a route from which day to which day (open-ended when the end
-- is empty), with the start times of the morning and evening trips. A vehicle serves one route at a time: the service
-- refuses two active assignments of one vehicle that share a day, holding a lock on the vehicle row while it checks.
-- A route may have more than one vehicle at once; the API reports it. Drivers and caretakers (TRN-11, TRN-12) are
-- added when HR employee records exist. Times are HH:MM text like transport_route_stops. Permissions
-- trn.transport_route_vehicle_mappings.* already exist (000007).

CREATE TABLE transport_route_vehicles (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    route_id           uuid NOT NULL,
    vehicle_id         uuid NOT NULL,
    effective_from     date NOT NULL,
    effective_to       date,
    morning_trip_start text CHECK (morning_trip_start ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    evening_trip_start text CHECK (evening_trip_start ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    status             text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    remarks            text CHECK (remarks IS NULL OR length(remarks) <= 500),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    created_by         uuid,
    updated_by         uuid,
    deleted_at         timestamptz,
    CHECK (effective_to IS NULL OR effective_to >= effective_from),
    FOREIGN KEY (tenant_id, route_id)   REFERENCES transport_routes (tenant_id, id),
    FOREIGN KEY (tenant_id, vehicle_id) REFERENCES transport_vehicles (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE transport_route_vehicles IS 'Which vehicle runs a transport route, for which dates (TRN-16). No driver yet.';
CREATE INDEX transport_route_vehicles_vehicle_idx ON transport_route_vehicles (tenant_id, vehicle_id) WHERE deleted_at IS NULL;
CREATE INDEX transport_route_vehicles_route_idx ON transport_route_vehicles (tenant_id, route_id) WHERE deleted_at IS NULL;
CREATE TRIGGER transport_route_vehicles_updated_at BEFORE UPDATE ON transport_route_vehicles FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE transport_route_vehicles ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_route_vehicles_tenant ON transport_route_vehicles USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
