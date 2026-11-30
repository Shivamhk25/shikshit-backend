-- Attendance statuses (ATT-08): the marks a school uses on its registers (Present, Absent, Late and so on). Each
-- status belongs to one category, which the attendance reports will count by. At most one status per institute is the
-- default (the mark a student starts with). Permissions att.attendance_statuses.* already exist (000007); the Admin
-- reaches them through its *.*.* grant.

CREATE TABLE attendance_statuses (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code          text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name          text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    short_name    text CHECK (short_name IS NULL OR length(short_name) <= 20),
    category      text NOT NULL CHECK (category IN ('present', 'absent', 'late', 'excused', 'half_day', 'holiday')),
    color         text NOT NULL CHECK (color ~ '^#[0-9A-Fa-f]{6}$'),
    is_default    boolean NOT NULL DEFAULT false,
    display_order integer NOT NULL DEFAULT 0 CHECK (display_order BETWEEN 0 AND 100000),
    description   text CHECK (description IS NULL OR length(description) <= 500),
    status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    UNIQUE (tenant_id, id),
    CHECK (NOT is_default OR status = 'active')
);
COMMENT ON TABLE attendance_statuses IS 'Marks used on attendance registers (ATT-08), each in one category; at most one default per institute.';
CREATE UNIQUE INDEX attendance_statuses_tenant_code_uq ON attendance_statuses (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX attendance_statuses_one_default_uq ON attendance_statuses (tenant_id) WHERE is_default AND deleted_at IS NULL;
CREATE INDEX attendance_statuses_tenant_order_idx ON attendance_statuses (tenant_id, display_order, name) WHERE deleted_at IS NULL;
CREATE TRIGGER attendance_statuses_updated_at BEFORE UPDATE ON attendance_statuses FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE attendance_statuses ENABLE ROW LEVEL SECURITY;
CREATE POLICY attendance_statuses_tenant ON attendance_statuses USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
