-- Duty rosters (ACA-09): a standing plan for one duty type, for example "Gate duty every Monday from 1 June". A roster
-- says how the duty repeats (daily, weekly on a weekday, monthly on a day of the month), the dates it runs between, an
-- optional time, and whether it also runs on days the school is closed. It does not create duty assignments (ACA-19):
-- how a roster turns into assignments is a business rule still to be decided. Permissions aca.duty_rosters.* already
-- exist (000007); the default grants come from the aca.* wildcards of 000006.

CREATE TABLE duty_rosters (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code                text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    title               text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 100),
    duty_type_id        uuid NOT NULL,
    repeats             text NOT NULL CHECK (repeats IN ('daily', 'weekly', 'monthly')),
    weekday             text CHECK (weekday IN ('monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday', 'sunday')),
    day_of_month        integer CHECK (day_of_month BETWEEN 1 AND 31),
    from_date           date NOT NULL,
    until_date          date,
    start_time          text CHECK (start_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    end_time            text CHECK (end_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    include_closed_days boolean NOT NULL DEFAULT false,
    notes               text CHECK (notes IS NULL OR length(notes) <= 1000),
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    created_by          uuid,
    updated_by          uuid,
    deleted_at          timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, duty_type_id) REFERENCES duty_types (tenant_id, id),
    -- a weekday exactly when weekly, a day of the month exactly when monthly
    CONSTRAINT duty_rosters_pattern_ck CHECK ((repeats = 'weekly') = (weekday IS NOT NULL) AND (repeats = 'monthly') = (day_of_month IS NOT NULL)),
    CONSTRAINT duty_rosters_dates_ck CHECK (until_date IS NULL OR until_date >= from_date),
    CONSTRAINT duty_rosters_times_ck CHECK ((start_time IS NULL) = (end_time IS NULL) AND (start_time IS NULL OR end_time > start_time))
);
COMMENT ON TABLE duty_rosters IS 'Standing plans for a duty type: how it repeats and between which dates (ACA-09).';
CREATE UNIQUE INDEX duty_rosters_tenant_code_uq ON duty_rosters (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE INDEX duty_rosters_tenant_type_idx ON duty_rosters (tenant_id, duty_type_id) WHERE deleted_at IS NULL;
CREATE TRIGGER duty_rosters_updated_at BEFORE UPDATE ON duty_rosters FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE duty_rosters ENABLE ROW LEVEL SECURITY;
CREATE POLICY duty_rosters_tenant ON duty_rosters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
