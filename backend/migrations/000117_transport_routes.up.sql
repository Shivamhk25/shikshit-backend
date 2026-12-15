-- Transport routes (TRN-14): a named run from an origin to a destination, with which trips it makes (morning pickup,
-- drop after school, or both), its approximate length in metres and the estimated minutes per trip. The stops along a
-- route (TRN-19) and the vehicle that runs it (TRN-16) are separate mappings. Permissions trn.transport_routes.*
-- already exist (000007).

CREATE TABLE transport_routes (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code              text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name              text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    runs              text NOT NULL CHECK (runs IN ('pickup', 'drop', 'both')),
    origin            text NOT NULL CHECK (length(btrim(origin)) BETWEEN 1 AND 200),
    destination       text NOT NULL CHECK (length(btrim(destination)) BETWEEN 1 AND 200),
    distance_meters   integer NOT NULL CHECK (distance_meters BETWEEN 1 AND 500000),
    estimated_minutes integer NOT NULL CHECK (estimated_minutes BETWEEN 1 AND 600),
    description       text CHECK (description IS NULL OR length(description) <= 500),
    status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    created_by        uuid,
    updated_by        uuid,
    deleted_at        timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE transport_routes IS 'Routes of school transport, origin to destination, with length and trip time (TRN-14).';
CREATE UNIQUE INDEX transport_routes_tenant_code_uq ON transport_routes (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER transport_routes_updated_at BEFORE UPDATE ON transport_routes FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE transport_routes ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_routes_tenant ON transport_routes USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
