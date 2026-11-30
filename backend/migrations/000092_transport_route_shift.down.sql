DROP INDEX IF EXISTS transport_routes_tenant_shift_idx;
ALTER TABLE transport_routes DROP COLUMN IF EXISTS shift;
