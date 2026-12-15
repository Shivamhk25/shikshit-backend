-- 000120_access_delegations (IAM-06): a time-boxed loan of one role's permissions to another user. Provisional number;
-- renumber at merge with ops/migration-renumber.sh (decision 0033).
--
-- Whether a delegation applies is decided by the clock when access is resolved (starts_at <= now < ends_at, not
-- revoked, grantor still holds every permission of the role), never by a job. Rows are kept after they end so the
-- access review can list expired and revoked ones. The maximum length is a rule in code, not here.
CREATE TABLE access_delegations (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    grantee_id  uuid NOT NULL,
    role_id     uuid NOT NULL,
    grantor_id  uuid NOT NULL,
    starts_at   timestamptz NOT NULL,
    ends_at     timestamptz NOT NULL,
    reason      text NOT NULL CHECK (char_length(btrim(reason)) BETWEEN 1 AND 300),
    revoked_at  timestamptz,
    revoked_by  uuid,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (grantee_id <> grantor_id),
    CHECK (ends_at > starts_at),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, grantee_id) REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, grantor_id) REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, role_id) REFERENCES roles (tenant_id, id),
    FOREIGN KEY (tenant_id, revoked_by) REFERENCES users (tenant_id, id)
);
COMMENT ON TABLE access_delegations IS 'IAM-06: a role lent to a user for a period by a grantor who holds all of it. Applies only while starts_at <= now < ends_at, revoked_at IS NULL and the grantor still holds the permissions; checked at access resolution.';
CREATE INDEX access_delegations_grantee_idx ON access_delegations (tenant_id, grantee_id, ends_at DESC);
CREATE INDEX access_delegations_created_idx ON access_delegations (tenant_id, created_at DESC);

ALTER TABLE access_delegations ENABLE ROW LEVEL SECURITY;
CREATE POLICY access_delegations_tenant ON access_delegations USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- A new or revoked delegation changes what the grantee may do: their apps refetch access.
CREATE OR REPLACE FUNCTION bump_delegation_grantee() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS
$$
BEGIN
    UPDATE users SET access_version = access_version + 1 WHERE tenant_id = NEW.tenant_id AND id = NEW.grantee_id;
    RETURN NULL;
END
$$;
CREATE TRIGGER access_delegations_bump AFTER INSERT OR UPDATE ON access_delegations FOR EACH ROW EXECUTE FUNCTION bump_delegation_grantee();
