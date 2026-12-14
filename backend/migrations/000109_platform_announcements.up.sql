-- 000109_platform_announcements: SAD-08 notices broadcast by the Shikshit team and the platform's read-only
-- maintenance mode (decision 0034). Platform-level data: no tenant_id, only the platform tier reads or writes it.
-- Institutes see it through GET /app-config, which the service serves from a platform-tier transaction.

CREATE TABLE platform_announcements (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    title         text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 120),
    body          text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 2000),
    severity      text NOT NULL DEFAULT 'info' CHECK (severity IN ('info', 'warning', 'critical')),
    institute_ids uuid[] NOT NULL DEFAULT '{}',
    starts_at     timestamptz NOT NULL DEFAULT now(),
    ends_at       timestamptz NOT NULL,
    created_by    uuid REFERENCES platform_users(id),
    created_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at)
);
COMMENT ON TABLE platform_announcements IS 'Notices from the Shikshit team. institute_ids empty = every institute. Withdrawn notices are deleted (the audit trail keeps them).';
COMMENT ON COLUMN platform_announcements.institute_ids IS 'Target institutes; empty means all. Not a foreign key: it is a filter, and a deleted institute simply never matches.';
CREATE INDEX platform_announcements_active_idx ON platform_announcements (ends_at);
ALTER TABLE platform_announcements ENABLE ROW LEVEL SECURITY;
CREATE POLICY platform_announcements_platform ON platform_announcements FOR ALL USING (app_is_platform()) WITH CHECK (app_is_platform());

-- One row: the platform is either in maintenance or not.
CREATE TABLE platform_maintenance (
    singleton  boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    enabled    boolean NOT NULL DEFAULT false,
    message    text NOT NULL DEFAULT '' CHECK (length(message) <= 500),
    eta        timestamptz,
    updated_by uuid REFERENCES platform_users(id),
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE platform_maintenance IS 'Read-only maintenance mode. While enabled, institute users can read but every change is refused with 503.';
INSERT INTO platform_maintenance (singleton) VALUES (true);
ALTER TABLE platform_maintenance ENABLE ROW LEVEL SECURITY;
CREATE POLICY platform_maintenance_platform ON platform_maintenance FOR ALL USING (app_is_platform()) WITH CHECK (app_is_platform());
