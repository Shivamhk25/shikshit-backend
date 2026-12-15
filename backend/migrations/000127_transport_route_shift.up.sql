-- Transport route shift (A-32 b): an optional free-text shift, for example "Morning shift", that routes can be
-- filtered by. Free text because schools name and split their shifts differently.
ALTER TABLE transport_routes ADD COLUMN shift text CHECK (shift IS NULL OR length(btrim(shift)) BETWEEN 1 AND 30);
COMMENT ON COLUMN transport_routes.shift IS 'Optional shift the route belongs to, free text up to 30 characters (A-32).';
CREATE INDEX transport_routes_tenant_shift_idx ON transport_routes (tenant_id, lower(shift)) WHERE deleted_at IS NULL AND shift IS NOT NULL;
