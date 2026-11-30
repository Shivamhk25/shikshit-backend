-- Elections per year or per fee schedule, chosen by each school (founder). tenants.settings.feeElectionScope is
-- 'year' (absent means year) or 'schedule'. In year mode an election has no schedule and covers every schedule of its
-- year, as before; in schedule mode it names one schedule of its year and covers only that one. The Admin
-- (iam.institute_settings.manage) may change the mode only while the school has no elections, so both kinds never
-- mix. Billing (FEE-01, FEE-17) counts an election with no schedule or with the schedule being billed.
INSERT INTO permissions (code, module, resource, action, sensitive) VALUES
    ('iam.institute_settings.view',   'iam', 'institute_settings', 'view',   false),
    ('iam.institute_settings.manage', 'iam', 'institute_settings', 'manage', false)
ON CONFLICT (code) DO NOTHING;

ALTER TABLE student_fee_elections ADD COLUMN schedule_id uuid;
ALTER TABLE student_fee_elections ADD CONSTRAINT student_fee_elections_schedule_fk FOREIGN KEY (tenant_id, schedule_id) REFERENCES fee_schedules (tenant_id, id);
COMMENT ON COLUMN student_fee_elections.schedule_id IS 'Set only when the school records elections per fee schedule (tenants.settings.feeElectionScope).';
DROP INDEX student_fee_elections_once_uq;
CREATE UNIQUE INDEX student_fee_elections_once_uq ON student_fee_elections (tenant_id, student_id, fee_type_id, year_id) WHERE deleted_at IS NULL AND schedule_id IS NULL;
CREATE UNIQUE INDEX student_fee_elections_once_schedule_uq ON student_fee_elections (tenant_id, student_id, fee_type_id, schedule_id) WHERE deleted_at IS NULL AND schedule_id IS NOT NULL;

-- Institutes cannot write to tenants, so this narrow function does the one allowed write, for the caller's own
-- institute only. WHO may call it is decided by the API; the audit row is written by the caller.
CREATE FUNCTION set_fee_election_scope(p_scope text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS
$$
DECLARE
    v_tenant uuid := app_current_tenant();
BEGIN
    IF v_tenant IS NULL THEN
        RAISE EXCEPTION 'no institute is bound to this session' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF p_scope NOT IN ('year', 'schedule') THEN
        RAISE EXCEPTION 'fee election scope must be year or schedule' USING ERRCODE = 'check_violation';
    END IF;
    IF EXISTS (SELECT 1 FROM student_fee_elections WHERE tenant_id = v_tenant AND deleted_at IS NULL)
       AND COALESCE((SELECT settings->>'feeElectionScope' FROM tenants WHERE id = v_tenant), 'year') <> p_scope THEN
        RAISE EXCEPTION 'elections_exist' USING ERRCODE = 'check_violation';
    END IF;
    UPDATE tenants SET settings = jsonb_set(COALESCE(settings, '{}'::jsonb), '{feeElectionScope}', to_jsonb(p_scope))
    WHERE id = v_tenant AND deleted_at IS NULL;
END
$$;
REVOKE ALL ON FUNCTION set_fee_election_scope(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION set_fee_election_scope(text) TO shikshit_app;
