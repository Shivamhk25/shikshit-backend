-- Grade scales (EXM-07): a school defines its own scales (for example a 9-point scale for Classes 9 to 12 and a
-- 5-point scale for the primary classes), so no board's rules are built in. A scale is a list of bands; each band
-- gives a grade label to a range of percentages, in basis points (91% = 9100), both ends included, with an optional
-- grade point. Bands of one scale must not overlap; the service checks that under a per-scale lock.
-- Permissions exm.grade_scales.* already exist (000007) and cover the bands as well.

CREATE TABLE grade_scales (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    description text CHECK (description IS NULL OR length(description) <= 500),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE grade_scales IS 'A school-defined grading scale (EXM-07); its bands are in grade_scale_bands.';
CREATE UNIQUE INDEX grade_scales_tenant_code_uq ON grade_scales (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER grade_scales_updated_at BEFORE UPDATE ON grade_scales FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE grade_scales ENABLE ROW LEVEL SECURITY;
CREATE POLICY grade_scales_tenant ON grade_scales USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE grade_scale_bands (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    scale_id    uuid NOT NULL,
    grade       text NOT NULL CHECK (length(btrim(grade)) BETWEEN 1 AND 20),
    min_percent integer NOT NULL CHECK (min_percent BETWEEN 0 AND 10000),
    max_percent integer NOT NULL CHECK (max_percent BETWEEN 0 AND 10000),
    grade_point numeric(5, 2) CHECK (grade_point IS NULL OR grade_point BETWEEN 0 AND 100),
    color       text CHECK (color IS NULL OR color ~ '^#[0-9A-Fa-f]{6}$'),
    remarks     text CHECK (remarks IS NULL OR length(remarks) <= 200),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    FOREIGN KEY (tenant_id, scale_id) REFERENCES grade_scales (tenant_id, id),
    UNIQUE (tenant_id, id),
    CHECK (min_percent <= max_percent)
);
COMMENT ON TABLE grade_scale_bands IS 'One grade of a grade scale: a percentage range in basis points, both ends included, and an optional grade point (EXM-07).';
CREATE UNIQUE INDEX grade_scale_bands_grade_uq ON grade_scale_bands (tenant_id, scale_id, lower(grade)) WHERE deleted_at IS NULL;
CREATE INDEX grade_scale_bands_scale_idx ON grade_scale_bands (tenant_id, scale_id, min_percent) WHERE deleted_at IS NULL;
CREATE TRIGGER grade_scale_bands_updated_at BEFORE UPDATE ON grade_scale_bands FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE grade_scale_bands ENABLE ROW LEVEL SECURITY;
CREATE POLICY grade_scale_bands_tenant ON grade_scale_bands USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
