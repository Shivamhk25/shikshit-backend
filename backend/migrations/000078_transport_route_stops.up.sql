-- Transport route stops (TRN-19): the stops a route serves, in order. Stop numbers run 1, 2, 3 ... per route with no
-- gaps; the service keeps them so under a lock on the route row (adding in the middle moves the later stops down one,
-- removing closes the gap). The uniqueness of a number is checked at commit, because moving stops renumbers several
-- rows in one transaction. A stop is on a route at most once. Times are HH:MM text like campuses.staff_due_in, so they
-- compare as text. Permissions trn.transport_route_stop_mappings.* already exist (000007).

CREATE TABLE transport_route_stops (
    id                             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    route_id                       uuid NOT NULL,
    stop_id                        uuid NOT NULL,
    stop_number                    integer NOT NULL CHECK (stop_number BETWEEN 1 AND 200),
    stop_type                      text NOT NULL CHECK (stop_type IN ('pickup', 'drop', 'both')),
    pickup_arrival                 text CHECK (pickup_arrival ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    pickup_departure               text CHECK (pickup_departure ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    drop_arrival                   text CHECK (drop_arrival ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    drop_departure                 text CHECK (drop_departure ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    distance_from_previous_meters  integer CHECK (distance_from_previous_meters BETWEEN 0 AND 500000),
    remarks                        text CHECK (remarks IS NULL OR length(remarks) <= 500),
    status                         text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at                     timestamptz NOT NULL DEFAULT now(),
    updated_at                     timestamptz NOT NULL DEFAULT now(),
    created_by                     uuid,
    updated_by                     uuid,
    deleted_at                     timestamptz,
    CHECK (pickup_departure IS NULL OR pickup_arrival IS NULL OR pickup_departure >= pickup_arrival),
    CHECK (drop_departure IS NULL OR drop_arrival IS NULL OR drop_departure >= drop_arrival),
    FOREIGN KEY (tenant_id, route_id) REFERENCES transport_routes (tenant_id, id),
    FOREIGN KEY (tenant_id, stop_id)  REFERENCES transport_stops (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT transport_route_stops_number_excl EXCLUDE USING btree (tenant_id WITH =, route_id WITH =, stop_number WITH =)
        WHERE (deleted_at IS NULL) DEFERRABLE INITIALLY DEFERRED
);
COMMENT ON TABLE transport_route_stops IS 'The stops of a transport route in order, with pickup and drop times (TRN-19).';
CREATE UNIQUE INDEX transport_route_stops_route_stop_uq ON transport_route_stops (tenant_id, route_id, stop_id) WHERE deleted_at IS NULL;
CREATE INDEX transport_route_stops_stop_idx ON transport_route_stops (tenant_id, stop_id) WHERE deleted_at IS NULL;
CREATE TRIGGER transport_route_stops_updated_at BEFORE UPDATE ON transport_route_stops FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE transport_route_stops ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_route_stops_tenant ON transport_route_stops USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
