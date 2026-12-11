-- Daily diary (ACA-07): what a class section was taught on a day and the homework it was given, written by its teacher
-- and read by the families of that class section (SLF-04). One row per entry; a class section may have several entries
-- a day (one per period or subject). Rules kept in the service (CTO defaults, A-39): a teacher writes only for the
-- class sections assigned to them; an entry is changed or deleted only on its own date (India time); the Admin and
-- the Principal (tenant-wide aca.daily_diary.*) may write for any class section. Attachments are a follow-up.
-- The permissions aca.daily_diary.* are already in the catalog (000007).

CREATE TABLE daily_diary_entries (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    class_section_id uuid NOT NULL,
    entry_date       date NOT NULL,
    subject_id       uuid,
    period           smallint CHECK (period IS NULL OR period BETWEEN 1 AND 12),
    taught           text CHECK (taught IS NULL OR length(taught) <= 2000),
    homework         text NOT NULL CHECK (length(btrim(homework)) BETWEEN 1 AND 2000),
    homework_due     date,
    family_note      text CHECK (family_note IS NULL OR length(family_note) <= 1000),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    created_by       uuid,
    updated_by       uuid,
    deleted_at       timestamptz,
    FOREIGN KEY (tenant_id, class_section_id) REFERENCES class_section_mappings (tenant_id, id),
    FOREIGN KEY (tenant_id, subject_id)       REFERENCES subjects (tenant_id, id),
    CONSTRAINT daily_diary_entries_due_ck CHECK (homework_due IS NULL OR homework_due >= entry_date),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE daily_diary_entries IS 'Daily diary of a class section (ACA-07): taught, homework, a note for families. Read by families in SLF-04.';
CREATE INDEX daily_diary_entries_day_idx ON daily_diary_entries (tenant_id, class_section_id, entry_date) WHERE deleted_at IS NULL;
CREATE TRIGGER daily_diary_entries_updated_at BEFORE UPDATE ON daily_diary_entries FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE daily_diary_entries ENABLE ROW LEVEL SECURITY;
CREATE POLICY daily_diary_entries_tenant ON daily_diary_entries USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- The Teacher template holds aca.*.view with scope class_section, so teachers already read the diary of their class
-- sections; this lets them write it, for the same sections. Templates (new institutes) and the unedited copies of the
-- teacher role in existing institutes, as 000062 does. Admin (*.*.*) and Principal (aca.*.*) already hold it tenant-wide.
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('teacher', 'aca.daily_diary.view',   'class_section'),
    ('teacher', 'aca.daily_diary.create', 'class_section'),
    ('teacher', 'aca.daily_diary.edit',   'class_section'),
    ('teacher', 'aca.daily_diary.delete', 'class_section')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, p.code, 'class_section'
FROM roles r
CROSS JOIN unnest(ARRAY['aca.daily_diary.view', 'aca.daily_diary.create', 'aca.daily_diary.edit', 'aca.daily_diary.delete']) AS p(code)
WHERE r.template_code = 'teacher' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
