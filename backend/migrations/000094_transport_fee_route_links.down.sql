-- Linked rates get the route's or stop's name back as their text.
ALTER TABLE transport_fee_rates DROP CONSTRAINT transport_fee_rates_ref_ck;
UPDATE transport_fee_rates f SET applies_to_ref = r.name FROM transport_routes r WHERE r.tenant_id = f.tenant_id AND r.id = f.route_id;
UPDATE transport_fee_rates f SET applies_to_ref = s.name FROM transport_stops s WHERE s.tenant_id = f.tenant_id AND s.id = f.stop_id;
ALTER TABLE transport_fee_rates DROP COLUMN route_id, DROP COLUMN stop_id;
ALTER TABLE transport_fee_rates ADD CONSTRAINT transport_fee_rates_ref_ck CHECK ((applies_to IN ('route', 'stop')) = (applies_to_ref IS NOT NULL));
COMMENT ON COLUMN transport_fee_rates.applies_to_ref IS 'The route or stop name when applies_to is route or stop (until the transport module has routes).';
