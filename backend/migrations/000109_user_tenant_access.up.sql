-- Multi-institute access (IAM-08). Each institute keeps its own user row for a person; a link joins two of them so one
-- login can switch between institutes. A link is usable only when BOTH institutes hold it (one row each, written in
-- each institute's own row-level-security context), so neither side can reach into the other alone. A switch opens a
-- new session in exactly one institute; nothing is shared between the two sessions.
-- Who may create or revoke links is an open question (APPROVALS), so this migration adds no write path; the table is
-- filled by whatever answers that question. Rows here are only ever read through the owner institute's RLS context.

CREATE TABLE user_tenant_access (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id          uuid NOT NULL,
    target_tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    target_user_id   uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    revoked_at       timestamptz,
    CONSTRAINT user_tenant_access_other_ck CHECK (tenant_id <> target_tenant_id),
    FOREIGN KEY (tenant_id, user_id)               REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (target_tenant_id, target_user_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE user_tenant_access IS 'IAM-08: this institute''s user may switch to target_user_id in target_tenant_id. Usable only when the target institute holds the mirror row (swapped columns).';
CREATE UNIQUE INDEX user_tenant_access_live_uq ON user_tenant_access (tenant_id, user_id, target_tenant_id) WHERE revoked_at IS NULL;
CREATE INDEX user_tenant_access_user_idx ON user_tenant_access (tenant_id, user_id) WHERE revoked_at IS NULL;
ALTER TABLE user_tenant_access ENABLE ROW LEVEL SECURITY;
CREATE POLICY user_tenant_access_tenant ON user_tenant_access USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- The public face of an institute by id (code, name, status): what resolve_tenant() returns for a code. Needed to name
-- a link's target, because RLS lets an institute read only its own tenants row.
CREATE OR REPLACE FUNCTION tenant_public(p_id uuid)
RETURNS TABLE (id uuid, code citext, name text, status text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS
$$
    SELECT t.id, t.code, t.name, t.status FROM tenants t WHERE t.id = p_id AND t.deleted_at IS NULL
$$;
REVOKE ALL ON FUNCTION tenant_public(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tenant_public(uuid) TO shikshit_app;
