-- SAD-10: exactly one template may be the Admin template (provision_tenant_roles makes it the read-only system role).
CREATE UNIQUE INDEX role_templates_one_admin_uq ON role_templates (is_admin) WHERE is_admin;

-- Institute roles are row-level secured per tenant, so the console (platform tier) cannot count them directly. This
-- returns only counts per template, for the platform tier.
CREATE OR REPLACE FUNCTION role_template_use() RETURNS TABLE (template_code text, live integer, total integer)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS
$$
BEGIN
    IF NOT app_is_platform() THEN
        RAISE EXCEPTION 'only the platform tier may read template usage' USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN QUERY
        SELECT r.template_code, (count(*) FILTER (WHERE r.deleted_at IS NULL))::integer, count(*)::integer
        FROM roles r WHERE r.template_code IS NOT NULL GROUP BY r.template_code;
END
$$;
REVOKE ALL ON FUNCTION role_template_use() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION role_template_use() TO shikshit_app;
