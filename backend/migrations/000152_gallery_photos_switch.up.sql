-- A per-institute switch for children's photos (COM-01, COM-02). While APPROVALS A-66 is open (no virus scan yet), a
-- school turns photo upload and the gallery on only when it accepts that. It lives in tenants.settings.galleryPhotosEnabled
-- (absent means off) and is independent of the Communication module. Institutes cannot write to tenants, so this narrow
-- function does the one allowed write, for the caller's own institute only. WHO may call it is decided by the API
-- (iam.institute_settings.manage); the audit row is written by the caller. Same pattern as set_fee_election_scope (000064).
CREATE FUNCTION set_gallery_photos_enabled(p_enabled boolean) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS
$$
DECLARE
    v_tenant uuid := app_current_tenant();
BEGIN
    IF v_tenant IS NULL THEN
        RAISE EXCEPTION 'no institute is bound to this session' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_enabled IS NULL THEN
        RAISE EXCEPTION 'the switch must be true or false' USING ERRCODE = 'check_violation';
    END IF;
    UPDATE tenants SET settings = jsonb_set(COALESCE(settings, '{}'::jsonb), '{galleryPhotosEnabled}', to_jsonb(p_enabled))
    WHERE id = v_tenant AND deleted_at IS NULL;
END
$$;
REVOKE ALL ON FUNCTION set_gallery_photos_enabled(boolean) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION set_gallery_photos_enabled(boolean) TO shikshit_app;
