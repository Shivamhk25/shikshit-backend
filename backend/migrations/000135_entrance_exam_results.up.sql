-- Entrance exam results (EXM-04): the marks of each registered candidate (EXM-09), or an absent flag. Until the results are published the rank is worked out
-- when read (so a withdrawal moves it at once); publishing stores it, and stored ranks are the published ones. Whether a candidate qualified is worked out when read, from the
-- passing marks (the exam's, or the ones frozen when the results were published).
-- A candidate is an applicant who is not a student yet. The rows hold no name; the API still treats them as personal
-- data (tenant-wide grants only, audited reads).
-- Publishing (entrance_exam_result_publications) freezes the exam's results: after it the database refuses every
-- insert and update of a result unless the transaction declares a correction (set_config('shikshit.result_correction',
-- 'on', true), only the correction operation does that). Each correction keeps the old and new values and the reason in
-- entrance_exam_result_corrections.
-- Permissions exm.entrance_exam_results.* exist (000007). Registrar: view (000006) and create. Edit (publish and correct)
-- stays with the Principal and Admin. Teacher: none (it received them at class-section scope in 000082).

-- lets a result point at a registration and the exam it is for, so the two cannot disagree
CREATE UNIQUE INDEX entrance_exam_registrations_with_exam_uq ON entrance_exam_registrations (tenant_id, id, entrance_exam_id);

CREATE TABLE entrance_exam_results (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    entrance_exam_id uuid NOT NULL,
    registration_id  uuid NOT NULL,
    absent           boolean NOT NULL,
    marks            numeric(8,2) CHECK (marks >= 0),
    rank             integer CHECK (rank > 0),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    FOREIGN KEY (tenant_id, registration_id, entrance_exam_id) REFERENCES entrance_exam_registrations (tenant_id, id, entrance_exam_id),
    FOREIGN KEY (tenant_id, entrance_exam_id) REFERENCES entrance_exams (tenant_id, id),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, registration_id),
    CHECK (absent = (marks IS NULL)),
    CHECK (NOT absent OR rank IS NULL)
);
COMMENT ON TABLE entrance_exam_results IS 'One result per entrance exam candidate: marks or absent, and the rank, filled in at publishing and when a correction changes it (competition ranking, equal marks share a rank, absent candidates have none) (EXM-04).';
CREATE INDEX entrance_exam_results_exam_idx ON entrance_exam_results (tenant_id, entrance_exam_id);
-- updated_at and updated_by say when and by whom the marks were last entered or overwritten; a rank-only write leaves them alone
CREATE TRIGGER entrance_exam_results_updated_at BEFORE UPDATE ON entrance_exam_results FOR EACH ROW
    WHEN (OLD.absent IS DISTINCT FROM NEW.absent OR OLD.marks IS DISTINCT FROM NEW.marks) EXECUTE FUNCTION set_updated_at();
ALTER TABLE entrance_exam_results ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_results_tenant ON entrance_exam_results USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE entrance_exam_result_publications (
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    entrance_exam_id uuid NOT NULL,
    max_marks        integer NOT NULL,
    passing_marks    numeric(8,2) NOT NULL,
    published_at     timestamptz NOT NULL DEFAULT now(),
    published_by     uuid,
    PRIMARY KEY (tenant_id, entrance_exam_id),
    FOREIGN KEY (tenant_id, entrance_exam_id) REFERENCES entrance_exams (tenant_id, id)
);
COMMENT ON TABLE entrance_exam_result_publications IS 'The results of an exam are published once; the exam''s maximum and passing marks at that moment are kept here and used from then on (EXM-04).';
ALTER TABLE entrance_exam_result_publications ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_result_publications_tenant ON entrance_exam_result_publications USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE entrance_exam_result_corrections (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    result_id     uuid NOT NULL,
    before_absent boolean,
    before_marks  numeric(8,2),
    after_absent  boolean NOT NULL,
    after_marks   numeric(8,2),
    reason        text NOT NULL CHECK (length(btrim(reason)) BETWEEN 5 AND 500),
    corrected_by  uuid,
    corrected_at  timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, result_id) REFERENCES entrance_exam_results (tenant_id, id)
);
COMMENT ON TABLE entrance_exam_result_corrections IS 'Every change to a published result, with the reason (before_* are empty when the candidate had no result). Never updated or deleted (EXM-04).';
CREATE INDEX entrance_exam_result_corrections_result_idx ON entrance_exam_result_corrections (tenant_id, result_id);
ALTER TABLE entrance_exam_result_corrections ENABLE ROW LEVEL SECURITY;
CREATE POLICY entrance_exam_result_corrections_tenant ON entrance_exam_result_corrections USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Both guards let a tenant purge through: the purge (deleting a tenant, which cascades to these tables) declares it with
-- set_config('shikshit.tenant_purge', 'on', true). Nothing else may delete a published result or a history row.
CREATE FUNCTION entrance_exam_results_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    published boolean;
BEGIN
    IF current_setting('shikshit.tenant_purge', true) = 'on' AND TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    IF current_setting('shikshit.result_correction', true) IS DISTINCT FROM 'on' OR TG_OP = 'DELETE' THEN
        -- a delete is judged on the row being removed; an update on both the old and the new exam of the row
        SELECT EXISTS (SELECT 1 FROM entrance_exam_result_publications p
                        WHERE (TG_OP <> 'INSERT' AND p.tenant_id = OLD.tenant_id AND p.entrance_exam_id = OLD.entrance_exam_id)
                           OR (TG_OP <> 'DELETE' AND p.tenant_id = NEW.tenant_id AND p.entrance_exam_id = NEW.entrance_exam_id)) INTO published;
        IF published THEN
            RAISE EXCEPTION 'the results of this entrance exam are published' USING ERRCODE = 'check_violation', CONSTRAINT = 'entrance_exam_results_published_ck';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER entrance_exam_results_frozen BEFORE INSERT OR UPDATE OR DELETE ON entrance_exam_results FOR EACH ROW EXECUTE FUNCTION entrance_exam_results_frozen();

CREATE FUNCTION entrance_exam_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND current_setting('shikshit.tenant_purge', true) = 'on' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'check_violation';
END;
$$;
CREATE TRIGGER entrance_exam_result_publications_append_only BEFORE UPDATE OR DELETE ON entrance_exam_result_publications FOR EACH ROW EXECUTE FUNCTION entrance_exam_append_only();
CREATE TRIGGER entrance_exam_result_corrections_append_only BEFORE UPDATE OR DELETE ON entrance_exam_result_corrections FOR EACH ROW EXECUTE FUNCTION entrance_exam_append_only();

-- Registrar enters results (create); publishing and correcting need edit, which the Registrar does not get.
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES ('registrar', 'exm.entrance_exam_results.create', 'tenant')
ON CONFLICT DO NOTHING;
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT ro.tenant_id, ro.id, 'exm.entrance_exam_results.create', 'tenant'
FROM roles ro WHERE ro.template_code = 'registrar' AND ro.deleted_at IS NULL AND NOT ro.is_system
ON CONFLICT DO NOTHING;

-- Teachers get no access to applicants' results: remove the class-section grants 000082 gave (a school that granted
-- them school-wide on purpose keeps them).
DELETE FROM role_template_permissions WHERE template_code = 'teacher' AND scope = 'class_section' AND permission_code LIKE 'exm.entrance_exam_results.%';
DELETE FROM role_permissions rp USING roles r
WHERE rp.role_id = r.id AND rp.tenant_id = r.tenant_id AND r.template_code = 'teacher' AND NOT r.is_system AND r.deleted_at IS NULL
  AND rp.scope = 'class_section' AND rp.permission_code LIKE 'exm.entrance_exam_results.%';
