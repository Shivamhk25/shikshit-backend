-- Duty types (ACA-25): the kinds of duty a school hands to its staff (gate duty, lunch supervision, exam
-- invigilation). A type has a school-typed code, who it is for (teaching staff, non-teaching staff or anyone), an
-- optional usual time, how many staff it needs, and whether the person must have a free period. Rosters (ACA-09) and
-- assignments (ACA-19) point at a type. Permissions aca.duty_types.* already exist (000007); the default grants come
-- from the aca.* wildcards of 000006 (Principal manages; Registrar, Teacher and HR manager view; Admin everything).

CREATE TABLE duty_types (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code              text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name              text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    staff_type        text NOT NULL CHECK (staff_type IN ('teaching', 'non_teaching', 'any')),
    start_time        text CHECK (start_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    end_time          text CHECK (end_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    staff_needed      integer NOT NULL DEFAULT 1 CHECK (staff_needed BETWEEN 1 AND 100),
    needs_free_period boolean NOT NULL DEFAULT false,
    display_order     integer NOT NULL DEFAULT 0 CHECK (display_order BETWEEN 0 AND 100000),
    description       text CHECK (description IS NULL OR length(description) <= 500),
    status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    created_by        uuid,
    updated_by        uuid,
    deleted_at        timestamptz,
    UNIQUE (tenant_id, id),
    -- both times or neither, and the end after the start (HH:MM text compares in time order)
    CONSTRAINT duty_types_times_ck CHECK ((start_time IS NULL) = (end_time IS NULL) AND (start_time IS NULL OR end_time > start_time))
);
COMMENT ON TABLE duty_types IS 'Kinds of staff duty, used by duty rosters and duty assignments (ACA-25).';
CREATE UNIQUE INDEX duty_types_tenant_code_uq ON duty_types (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER duty_types_updated_at BEFORE UPDATE ON duty_types FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE duty_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY duty_types_tenant ON duty_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
