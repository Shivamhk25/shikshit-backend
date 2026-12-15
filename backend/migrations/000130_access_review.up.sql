-- 000130_access_review (IAM-04, PROVISIONAL number: renumber at merge with ops/migration-renumber.sh, decision 0033).
-- Login history and access review. Sign-ins (and failures) were not recorded anywhere except users.last_login_at, so
-- sign_in_events keeps one append-only row per attempt; access_review_decisions keeps each keep/revoke decision.
-- IP address and user agent are personal data: the API shows them only with iam.login_network.view.

CREATE TABLE sign_in_events (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id        uuid,
    occurred_at    timestamptz NOT NULL DEFAULT now(),
    outcome        text NOT NULL CHECK (outcome IN ('success', 'failure')),
    method         text NOT NULL CHECK (method IN ('password', 'password_mfa')),
    failure_reason text CHECK (failure_reason IN ('invalid_credentials', 'locked', 'inactive')),
    client         text NOT NULL CHECK (client IN ('web', 'ios', 'android')),
    ip             inet,
    user_agent     text CHECK (user_agent IS NULL OR length(user_agent) <= 500),
    CHECK ((outcome = 'success') = (failure_reason IS NULL)),
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE sign_in_events IS 'One row per password sign-in attempt. user_id is NULL when the username matched no account. Append-only; retention is open (APPROVALS).';
CREATE INDEX sign_in_events_tenant_time_idx ON sign_in_events (tenant_id, occurred_at DESC);
CREATE INDEX sign_in_events_user_time_idx ON sign_in_events (tenant_id, user_id, occurred_at DESC);
ALTER TABLE sign_in_events ENABLE ROW LEVEL SECURITY;
CREATE POLICY sign_in_events_tenant ON sign_in_events USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
CREATE TRIGGER sign_in_events_immutable BEFORE UPDATE OR DELETE ON sign_in_events FOR EACH ROW EXECUTE FUNCTION forbid_log_mutation();
REVOKE UPDATE, DELETE, TRUNCATE ON sign_in_events FROM shikshit_app;

CREATE TABLE access_review_decisions (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id    uuid NOT NULL,
    decision   text NOT NULL CHECK (decision IN ('keep', 'revoke')),
    note       text CHECK (note IS NULL OR length(btrim(note)) BETWEEN 1 AND 500),
    decided_by uuid NOT NULL,
    decided_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, decided_by) REFERENCES users (tenant_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE access_review_decisions IS 'Periodic recertification: a reviewer keeps or revokes a user''s access. A decision is a record; revoking does not change the account (deactivate it in Users).';
CREATE INDEX access_review_decisions_user_idx ON access_review_decisions (tenant_id, user_id, decided_at DESC);
ALTER TABLE access_review_decisions ENABLE ROW LEVEL SECURITY;
CREATE POLICY access_review_decisions_tenant ON access_review_decisions USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
CREATE TRIGGER access_review_decisions_immutable BEFORE UPDATE OR DELETE ON access_review_decisions FOR EACH ROW EXECUTE FUNCTION forbid_log_mutation();
REVOKE UPDATE, DELETE, TRUNCATE ON access_review_decisions FROM shikshit_app;

-- iam.access_review.view and .export exist (000006). Only the Admin template (*.*.*) holds the two new codes by default.
INSERT INTO permissions (code, module, resource, action, sensitive) VALUES
    ('iam.access_review.decide', 'iam', 'access_review', 'decide', false),
    ('iam.login_network.view',   'iam', 'login_network',  'view',   true)
ON CONFLICT (code) DO NOTHING;
