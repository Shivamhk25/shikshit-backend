-- Timetable bell schedules (ACA-04, step 1 of docs/engineering/timetable-design.md, Option A). A bell schedule is the
-- shape of a school day for one division (or the institute default when division_id is null): which weekdays, which
-- periods and breaks, at what clock times. Plans and lessons (later steps) store only a period number, never a clock
-- time, so changing the timings never touches a lesson. Founder defaults Q2 to Q4: one schedule per division with an
-- institute default, weekdays Monday to Saturday (ISO 1..6, 7 allowed) per schedule, at most 12 periods a day, lengths
-- may differ per slot. Permissions aca.timetable_planner.* already exist (000007).
--
-- Held by the database: tenant isolation, composite tenant keys, valid weekdays and dates, valid slot kinds, a period
-- number only on period slots, 1..12 and unique within a schedule, a unique position, end after start. Held by the
-- service under an advisory lock (they look across rows): a division has one active schedule in force for a weekday
-- on any date, and slots in a day do not overlap and are in time order. Times are 'HH:MM' text, as in duty_types.

CREATE TABLE timetable_bell_schedules (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    division_id    uuid,
    name           text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    weekdays       smallint[] NOT NULL CHECK (cardinality(weekdays) BETWEEN 1 AND 7 AND weekdays <@ ARRAY[1,2,3,4,5,6,7]::smallint[]),
    effective_from date NOT NULL,
    effective_to   date,
    status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    created_by     uuid,
    updated_by     uuid,
    deleted_at     timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, division_id) REFERENCES school_divisions (tenant_id, id),
    CONSTRAINT timetable_bell_schedules_dates_ck CHECK (effective_to IS NULL OR effective_to >= effective_from)
);
COMMENT ON TABLE timetable_bell_schedules IS 'Shape of a school day per division (null = institute default): weekdays, dates in force (ACA-04).';
CREATE UNIQUE INDEX timetable_bell_schedules_name_uq ON timetable_bell_schedules
    (tenant_id, COALESCE(division_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name)) WHERE deleted_at IS NULL;
CREATE INDEX timetable_bell_schedules_division_idx ON timetable_bell_schedules (tenant_id, division_id, effective_from) WHERE deleted_at IS NULL;
CREATE TRIGGER timetable_bell_schedules_updated_at BEFORE UPDATE ON timetable_bell_schedules FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE timetable_bell_schedules ENABLE ROW LEVEL SECURITY;
CREATE POLICY timetable_bell_schedules_tenant ON timetable_bell_schedules USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE timetable_bell_slots (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    schedule_id uuid NOT NULL,
    position    smallint NOT NULL CHECK (position BETWEEN 1 AND 40),
    kind        text NOT NULL CHECK (kind IN ('period', 'short_break', 'lunch', 'assembly', 'other')),
    period_no   smallint CHECK (period_no BETWEEN 1 AND 12),
    label       text CHECK (label IS NULL OR length(label) <= 50),
    start_time  text NOT NULL CHECK (start_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    end_time    text NOT NULL CHECK (end_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, schedule_id) REFERENCES timetable_bell_schedules (tenant_id, id),
    CONSTRAINT timetable_bell_slots_position_uq UNIQUE (tenant_id, schedule_id, position),
    CONSTRAINT timetable_bell_slots_period_uq UNIQUE (tenant_id, schedule_id, period_no),
    CONSTRAINT timetable_bell_slots_period_ck CHECK ((kind = 'period') = (period_no IS NOT NULL)),
    CONSTRAINT timetable_bell_slots_times_ck CHECK (end_time > start_time)
);
COMMENT ON TABLE timetable_bell_slots IS 'Periods and breaks of a bell schedule; period_no (1..12) is what plans and the diary refer to (ACA-04).';
ALTER TABLE timetable_bell_slots ENABLE ROW LEVEL SECURITY;
CREATE POLICY timetable_bell_slots_tenant ON timetable_bell_slots USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
