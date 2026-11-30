-- Transport vehicles (TRN-15): the school's fleet, owned or hired. The registration number is checked loosely
-- (capitals, digits, spaces and hyphens, at least one letter and one digit) rather than against a state pattern, so
-- old, new and BH-series plates all fit; it is unique per institute ignoring spaces and hyphens. No driver details
-- here: drivers are TRN-11 and the vehicle a route uses is TRN-16. Permissions trn.transport_vehicles.* already exist
-- (000007).

CREATE TABLE transport_vehicles (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code                text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    registration_number text NOT NULL CHECK (
        registration_number ~ '^[A-Z0-9][A-Z0-9 -]{2,13}[A-Z0-9]$'
        AND registration_number ~ '[A-Z]' AND registration_number ~ '[0-9]'),
    vehicle_type        text NOT NULL CHECK (vehicle_type IN ('bus', 'mini_bus', 'van', 'auto', 'car', 'other')),
    make                text CHECK (make IS NULL OR length(make) <= 50),
    model               text CHECK (model IS NULL OR length(model) <= 50),
    color               text CHECK (color IS NULL OR length(color) <= 30),
    seating_capacity    integer NOT NULL CHECK (seating_capacity BETWEEN 1 AND 100),
    fuel_type           text CHECK (fuel_type IN ('diesel', 'petrol', 'cng', 'lpg', 'electric', 'hybrid')),
    is_owned            boolean NOT NULL DEFAULT true,
    description         text CHECK (description IS NULL OR length(description) <= 500),
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'under_maintenance', 'inactive')),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    created_by          uuid,
    updated_by          uuid,
    deleted_at          timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE transport_vehicles IS 'Vehicles of school transport, owned or hired (TRN-15). No driver details.';
CREATE UNIQUE INDEX transport_vehicles_tenant_code_uq ON transport_vehicles (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX transport_vehicles_tenant_registration_uq ON transport_vehicles (tenant_id, regexp_replace(registration_number, '[ -]', '', 'g'))
    WHERE deleted_at IS NULL;
CREATE TRIGGER transport_vehicles_updated_at BEFORE UPDATE ON transport_vehicles FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE transport_vehicles ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_vehicles_tenant ON transport_vehicles USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
