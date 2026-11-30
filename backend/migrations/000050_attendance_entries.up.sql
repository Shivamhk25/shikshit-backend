-- Attendance entries (ATT-01): the mark of one student on one attendance register (ATT-09), using one status (ATT-08).
-- The capture screen saves a whole class section in one call; a student without an entry is shown with the default status.
-- Permissions att.capture_attendance.* already exist (000007).

CREATE TABLE attendance_entries (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    register_id    uuid NOT NULL,
    student_id     uuid NOT NULL,
    status_id      uuid NOT NULL,
    early_checkout boolean NOT NULL DEFAULT false,
    note           text CHECK (note IS NULL OR length(note) <= 500),
    marked_by      uuid,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, register_id) REFERENCES attendance_registers (tenant_id, id),
    FOREIGN KEY (tenant_id, student_id)  REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, status_id)   REFERENCES attendance_statuses (tenant_id, id),
    UNIQUE (tenant_id, register_id, student_id)
);
COMMENT ON TABLE attendance_entries IS 'One student''s mark on one attendance register (ATT-01). Personal data of a child.';
CREATE INDEX attendance_entries_student_idx ON attendance_entries (tenant_id, student_id, created_at DESC);
CREATE INDEX attendance_entries_status_idx ON attendance_entries (tenant_id, status_id);
CREATE TRIGGER attendance_entries_updated_at BEFORE UPDATE ON attendance_entries FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE attendance_entries ENABLE ROW LEVEL SECURITY;
CREATE POLICY attendance_entries_tenant ON attendance_entries USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- When a day's attendance locks (ATT-01): at cutoff_time (India time) on the day, plus lock_after_days. After that only
-- a school-wide holder of att.capture_attendance.edit may change it. No row means the default: 23:59 the same day.
CREATE TABLE attendance_settings (
    tenant_id       uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    cutoff_time     time NOT NULL DEFAULT '23:59',
    lock_after_days integer NOT NULL DEFAULT 0 CHECK (lock_after_days BETWEEN 0 AND 60),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    updated_by      uuid
);
COMMENT ON TABLE attendance_settings IS 'When a day of attendance locks, per institute (ATT-01). Missing row = 23:59 the same day.';
CREATE TRIGGER attendance_settings_updated_at BEFORE UPDATE ON attendance_settings FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE attendance_settings ENABLE ROW LEVEL SECURITY;
CREATE POLICY attendance_settings_tenant ON attendance_settings USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
