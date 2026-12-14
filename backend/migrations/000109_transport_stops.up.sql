-- Transport stops (TRN-13): the places where a school vehicle picks up and drops students. A stop has a school-typed
-- code, an optional zone (free text used to group stops) and landmark, and an optional map position. Which routes
-- serve a stop is a separate mapping (TRN-19). Permissions trn.transport_stops.* already exist (000007); the default
-- grants come from the trn.* wildcards of 000006 (Transport manager manages; Principal and Accountant view).

CREATE TABLE transport_stops (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    zone        text CHECK (zone IS NULL OR length(btrim(zone)) BETWEEN 1 AND 100),
    landmark    text CHECK (landmark IS NULL OR length(landmark) <= 200),
    latitude    numeric(9, 6) CHECK (latitude BETWEEN -90 AND 90),
    longitude   numeric(9, 6) CHECK (longitude BETWEEN -180 AND 180),
    description text CHECK (description IS NULL OR length(description) <= 500),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id),
    CHECK ((latitude IS NULL) = (longitude IS NULL))
);
COMMENT ON TABLE transport_stops IS 'Pickup and drop points of school transport (TRN-13).';
CREATE UNIQUE INDEX transport_stops_tenant_code_uq ON transport_stops (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE INDEX transport_stops_tenant_zone_idx ON transport_stops (tenant_id, lower(zone)) WHERE deleted_at IS NULL;
CREATE TRIGGER transport_stops_updated_at BEFORE UPDATE ON transport_stops FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE transport_stops ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_stops_tenant ON transport_stops USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
