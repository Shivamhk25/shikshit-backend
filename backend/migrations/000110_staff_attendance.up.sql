-- 000110_staff_attendance: the daily attendance mark of one staff member (ATT-05).
-- A staff member is an institute user who is not linked to a guardian or a student. One row per user per day; a person
-- with no row is "not marked". The status set is fixed (the student statuses of ATT-08 are for children). This is HR
-- data (it feeds leave and payroll later), so the permissions are flagged sensitive and every read is written to
-- data_access_log by the service. Notes can name an illness: they are shown only to holders of the new permission
-- att.staff_attendance_notes.view. There is no leave table for staff yet (HRP), so on_leave carries no link.
-- Permissions att.staff_attendance.* exist (000007); no default grant is added here.

CREATE TABLE staff_attendance_entries (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id         uuid NOT NULL,
    attendance_date date NOT NULL,
    status          text NOT NULL CHECK (status IN ('present', 'late', 'absent', 'half_day', 'on_leave', 'official_duty')),
    note            text CHECK (note IS NULL OR length(note) BETWEEN 1 AND 500),
    marked_by       uuid,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, user_id, attendance_date),
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, marked_by) REFERENCES users (tenant_id, id)
);
COMMENT ON TABLE staff_attendance_entries IS 'One staff member''s mark for one day (ATT-05). HR data: reads are logged in data_access_log; note is shown only with att.staff_attendance_notes.view.';
CREATE INDEX staff_attendance_entries_day_idx ON staff_attendance_entries (tenant_id, attendance_date);
CREATE TRIGGER staff_attendance_entries_updated_at BEFORE UPDATE ON staff_attendance_entries FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE staff_attendance_entries ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_attendance_entries_tenant ON staff_attendance_entries USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

INSERT INTO permissions (code, module, resource, action, sensitive)
VALUES ('att.staff_attendance_notes.view', 'att', 'staff_attendance_notes', 'view', true)
ON CONFLICT (code) DO NOTHING;

-- Staff attendance is HR data: flag its four permissions sensitive so the role screen warns before granting them.
UPDATE permissions SET sensitive = true WHERE code LIKE 'att.staff_attendance.%';
