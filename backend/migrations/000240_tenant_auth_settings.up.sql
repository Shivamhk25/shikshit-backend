-- IAM-10: per-institute sign-in methods and session policy. One row per institute; no row means the platform defaults
-- (password sign-in on, Google off, 5 failures lock for 15 minutes, 30-day sessions, no idle limit, MFA rule unchanged).
-- Read on every password sign-in and refresh, so a change applies at once.

INSERT INTO permissions (code, module, resource, action, sensitive) VALUES
    ('iam.sign_in.view',   'iam', 'sign_in', 'view',   false),
    ('iam.sign_in.manage', 'iam', 'sign_in', 'manage', true)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE tenant_auth_settings (
    tenant_id              uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    password_login_enabled boolean NOT NULL DEFAULT true,
    google_login_enabled   boolean NOT NULL DEFAULT false,
    google_allowed_domains text[]  NOT NULL DEFAULT '{}',
    mfa_required_roles     text[]  NOT NULL DEFAULT '{}',
    session_days           integer NOT NULL DEFAULT 30 CHECK (session_days BETWEEN 1 AND 90),
    idle_timeout_minutes   integer CHECK (idle_timeout_minutes BETWEEN 5 AND 43200),
    max_failed_logins      integer NOT NULL DEFAULT 5 CHECK (max_failed_logins BETWEEN 3 AND 20),
    lock_minutes           integer NOT NULL DEFAULT 15 CHECK (lock_minutes BETWEEN 1 AND 1440),
    updated_by             uuid,
    updated_at             timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, updated_by) REFERENCES users (tenant_id, id)
);
COMMENT ON TABLE tenant_auth_settings IS 'Sign-in methods and session policy of one institute (IAM-10).';
COMMENT ON COLUMN tenant_auth_settings.mfa_required_roles IS 'Role codes whose holders must use two-step sign-in (in addition to the platform rule for admins).';
COMMENT ON COLUMN tenant_auth_settings.idle_timeout_minutes IS 'A session unused for this long must sign in again; NULL means no idle limit.';
ALTER TABLE tenant_auth_settings ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_auth_settings_tenant ON tenant_auth_settings USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
