-- Transport fee rates name a real route or stop (A-32 f). With the transport module (TRN) a rate for one route or one
-- stop points at it by id (route_id, stop_id, composite tenant foreign keys) and shows its name; without the module
-- the free text in applies_to_ref stays. A rate holds exactly one of the two. Nothing else about a rate changes: who
-- it applies to, its amount and its dates are as before.
ALTER TABLE transport_fee_rates
    ADD COLUMN route_id uuid,
    ADD COLUMN stop_id  uuid,
    ADD CONSTRAINT transport_fee_rates_route_fk FOREIGN KEY (tenant_id, route_id) REFERENCES transport_routes (tenant_id, id),
    ADD CONSTRAINT transport_fee_rates_stop_fk FOREIGN KEY (tenant_id, stop_id) REFERENCES transport_stops (tenant_id, id);
COMMENT ON COLUMN transport_fee_rates.route_id IS 'The route a route rate applies to, when the institute has the transport module (A-32).';
COMMENT ON COLUMN transport_fee_rates.stop_id IS 'The stop a stop rate applies to, when the institute has the transport module (A-32).';
COMMENT ON COLUMN transport_fee_rates.applies_to_ref IS 'The route or stop named in free text, when the rate does not point at one by id.';
CREATE INDEX transport_fee_rates_route_idx ON transport_fee_rates (tenant_id, route_id) WHERE route_id IS NOT NULL;
CREATE INDEX transport_fee_rates_stop_idx ON transport_fee_rates (tenant_id, stop_id) WHERE stop_id IS NOT NULL;
ALTER TABLE transport_fee_rates DROP CONSTRAINT transport_fee_rates_ref_ck;

-- Backfill, only in institutes with the transport module, only live rates: the text names a route (stop) by its code
-- (codes are unique, ignoring case) or else by its name when exactly one route (stop) has that name. Anything else
-- keeps its text and is listed by GET /transport-fees?unlinked=true.
WITH cand AS (
    SELECT f.id AS rate_id, r.id AS target, lower(r.code) = lower(btrim(f.applies_to_ref)) AS by_code
    FROM transport_fee_rates f
    JOIN tenant_modules m ON m.tenant_id = f.tenant_id AND m.module_code = 'trn' AND m.enabled
    JOIN transport_routes r ON r.tenant_id = f.tenant_id AND r.deleted_at IS NULL
        AND (lower(r.code) = lower(btrim(f.applies_to_ref)) OR lower(r.name) = lower(btrim(f.applies_to_ref)))
    WHERE f.applies_to = 'route' AND f.deleted_at IS NULL AND f.applies_to_ref IS NOT NULL
), pick AS (
    SELECT rate_id, COALESCE((array_agg(target) FILTER (WHERE by_code))[1],
        CASE WHEN count(*) FILTER (WHERE NOT by_code) = 1 THEN (array_agg(target) FILTER (WHERE NOT by_code))[1] END) AS target
    FROM cand GROUP BY rate_id
)
UPDATE transport_fee_rates f SET route_id = p.target, applies_to_ref = NULL FROM pick p WHERE f.id = p.rate_id AND p.target IS NOT NULL;

WITH cand AS (
    SELECT f.id AS rate_id, s.id AS target, lower(s.code) = lower(btrim(f.applies_to_ref)) AS by_code
    FROM transport_fee_rates f
    JOIN tenant_modules m ON m.tenant_id = f.tenant_id AND m.module_code = 'trn' AND m.enabled
    JOIN transport_stops s ON s.tenant_id = f.tenant_id AND s.deleted_at IS NULL
        AND (lower(s.code) = lower(btrim(f.applies_to_ref)) OR lower(s.name) = lower(btrim(f.applies_to_ref)))
    WHERE f.applies_to = 'stop' AND f.deleted_at IS NULL AND f.applies_to_ref IS NOT NULL
), pick AS (
    SELECT rate_id, COALESCE((array_agg(target) FILTER (WHERE by_code))[1],
        CASE WHEN count(*) FILTER (WHERE NOT by_code) = 1 THEN (array_agg(target) FILTER (WHERE NOT by_code))[1] END) AS target
    FROM cand GROUP BY rate_id
)
UPDATE transport_fee_rates f SET stop_id = p.target, applies_to_ref = NULL FROM pick p WHERE f.id = p.rate_id AND p.target IS NOT NULL;

-- a route rate holds its route by id or by name (one of the two), a stop rate its stop; other rates hold neither
ALTER TABLE transport_fee_rates ADD CONSTRAINT transport_fee_rates_ref_ck CHECK (CASE applies_to
    WHEN 'route' THEN stop_id IS NULL AND (route_id IS NULL) <> (applies_to_ref IS NULL)
    WHEN 'stop' THEN route_id IS NULL AND (stop_id IS NULL) <> (applies_to_ref IS NULL)
    ELSE route_id IS NULL AND stop_id IS NULL AND applies_to_ref IS NULL END);
