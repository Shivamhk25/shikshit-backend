-- 000135_devices: the device registry and device credentials (DEV-01, slice A). Provisional number (decision 0033).
-- A device is a piece of school hardware (GPS tracker, attendance terminal, card reader, locker controller, POS terminal,
-- tap reader). It has one active credential at a time: a random key shown once when it is created or rotated. Only the
-- SHA-256 of the key is stored.
CREATE TYPE device_class AS ENUM ('gps_tracker', 'attendance_terminal', 'card_reader', 'locker_controller', 'pos_terminal', 'tap_reader');

CREATE TABLE devices (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    device_class device_class NOT NULL,
    vendor       text NOT NULL CHECK (length(btrim(vendor)) BETWEEN 1 AND 100),
    model        text NOT NULL CHECK (length(btrim(model)) BETWEEN 1 AND 100),
    serial       text NOT NULL CHECK (length(btrim(serial)) BETWEEN 1 AND 100),
    name         text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 150),
    location     text CHECK (location IS NULL OR length(location) <= 200),
    status       text NOT NULL DEFAULT 'enabled' CHECK (status IN ('enabled', 'disabled')),
    last_seen_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    created_by   uuid,
    updated_by   uuid,
    deleted_at   timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE devices IS 'School hardware registered with the device gateway (DEV-01). Not personal data. last_seen_at is written by the gateway.';
CREATE UNIQUE INDEX devices_serial_uq ON devices (tenant_id, lower(serial)) WHERE deleted_at IS NULL;
CREATE INDEX devices_class_idx ON devices (tenant_id, device_class) WHERE deleted_at IS NULL;
CREATE TRIGGER devices_updated_at BEFORE UPDATE ON devices FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE devices ENABLE ROW LEVEL SECURITY;
CREATE POLICY devices_tenant ON devices USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE device_credentials (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    device_id  uuid NOT NULL,
    key_prefix text NOT NULL CHECK (length(key_prefix) BETWEEN 6 AND 16),
    key_hash   bytea NOT NULL CHECK (length(key_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    FOREIGN KEY (tenant_id, device_id) REFERENCES devices (tenant_id, id),
    UNIQUE (key_hash)
);
COMMENT ON TABLE device_credentials IS 'A device API key: only its SHA-256 and a short display prefix are kept. One row per key; rotation revokes the old row.';
CREATE UNIQUE INDEX device_credentials_active_uq ON device_credentials (tenant_id, device_id) WHERE revoked_at IS NULL;
ALTER TABLE device_credentials ENABLE ROW LEVEL SECURITY;
CREATE POLICY device_credentials_tenant ON device_credentials USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- One permission pair per device class, so a role can manage (say) locker controllers but not GPS trackers. The
-- console permission dev.device_management.* (catalog 000007) opens the screen; these decide which classes it shows.
INSERT INTO permissions (code, module, resource, action, sensitive)
SELECT 'dev.' || r || '.' || a, 'dev', r, a, false
FROM unnest(ARRAY['devices_gps_tracker', 'devices_attendance_terminal', 'devices_card_reader', 'devices_locker_controller',
                  'devices_pos_terminal', 'devices_tap_reader']) AS r, unnest(ARRAY['view', 'manage']) AS a
ON CONFLICT DO NOTHING;

-- Module spec defaults: manage = Transport Manager and Warden (Admin holds *.*.*), view = Principal. The backfill
-- covers every non-system copy of those roles in existing institutes, edited or not. A wildcard segment is either
-- '*' or a whole name (000004), so "dev.devices_*.*" is not possible: the managers get dev.device_management.* and
-- the twelve per-class codes listed out, which is no wider than dev.*.* but names what it grants. Holders' access
-- versions move through the role_permissions triggers (000004).
-- Note: serial is unique per institute across classes, so a 409 on a serial can reveal that it exists in a class
-- the caller may not see (accepted, DEV-01 review Low-1).
CREATE TEMP TABLE _dev_grants (template text, code text) ON COMMIT DROP;
INSERT INTO _dev_grants
SELECT t.template, c.code
FROM (VALUES ('transport_manager'), ('warden')) AS t(template),
     (SELECT 'dev.device_management.*' AS code
      UNION ALL
      SELECT 'dev.' || r || '.' || a
      FROM unnest(ARRAY['devices_gps_tracker', 'devices_attendance_terminal', 'devices_card_reader', 'devices_locker_controller',
                        'devices_pos_terminal', 'devices_tap_reader']) AS r, unnest(ARRAY['view', 'manage']) AS a) AS c;
INSERT INTO _dev_grants VALUES ('principal', 'dev.*.view');

INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT template, code, 'tenant' FROM _dev_grants
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, g.code, 'tenant'
FROM roles r
JOIN _dev_grants g ON g.template = r.template_code
WHERE r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
