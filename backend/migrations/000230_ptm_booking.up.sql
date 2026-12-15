-- Parent-teacher meeting booking (SLF-10). PROVISIONAL number: renumber at merge with ops/migration-renumber.sh (decision 0033).
-- Staff create a meeting day (ptm_events) with time slots per teacher (ptm_slots); a parent books a slot for one of
-- their children (ptm_bookings). Capacity is one booking per slot, enforced by a partial unique index, so two parents
-- racing for the last slot cannot both win. A booking names a child and a parent: personal data, reads are audited.

CREATE TABLE ptm_events (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id            uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    title                text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 120),
    venue                text CHECK (venue IS NULL OR length(venue) <= 200),
    mode                 text NOT NULL CHECK (mode IN ('in_person', 'online')),
    slot_minutes         int NOT NULL CHECK (slot_minutes BETWEEN 5 AND 120),
    cancel_cutoff_hours  int NOT NULL DEFAULT 24 CHECK (cancel_cutoff_hours BETWEEN 0 AND 168),
    status               text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'cancelled')),
    created_by           uuid NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    deleted_at           timestamptz,
    FOREIGN KEY (tenant_id, created_by) REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE ptm_events IS 'A parent-teacher meeting day with its venue, mode, slot length and the hours before a slot when parents may still cancel (SLF-10).';

CREATE TABLE ptm_slots (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    event_id        uuid NOT NULL,
    teacher_user_id uuid NOT NULL,
    starts_at       timestamptz NOT NULL,
    ends_at         timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, event_id) REFERENCES ptm_events (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, teacher_user_id) REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, id, event_id, teacher_user_id),
    -- a teacher cannot have two slots starting at the same moment, in any event
    UNIQUE (tenant_id, teacher_user_id, starts_at),
    CHECK (ends_at > starts_at)
);
COMMENT ON TABLE ptm_slots IS 'One time slot of one teacher in a meeting day; capacity is one booking (SLF-10).';
CREATE INDEX ptm_slots_event_idx ON ptm_slots (tenant_id, event_id, starts_at);

CREATE TABLE ptm_bookings (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    slot_id         uuid NOT NULL,
    event_id        uuid NOT NULL,
    teacher_user_id uuid NOT NULL,
    student_id      uuid NOT NULL,
    booked_by       uuid NOT NULL,
    status          text NOT NULL DEFAULT 'booked' CHECK (status IN ('booked', 'cancelled')),
    cancelled_at    timestamptz,
    cancel_reason   text CHECK (cancel_reason IN ('parent', 'event_cancelled')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, slot_id, event_id, teacher_user_id) REFERENCES ptm_slots (tenant_id, id, event_id, teacher_user_id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, student_id) REFERENCES students (tenant_id, id),
    FOREIGN KEY (tenant_id, booked_by) REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id),
    CHECK ((status = 'cancelled') = (cancelled_at IS NOT NULL))
);
COMMENT ON TABLE ptm_bookings IS 'A parent''s booking of a slot for one child (SLF-10). Names a child and a parent: personal data.';
-- capacity 1: a slot has at most one live booking
CREATE UNIQUE INDEX ptm_bookings_one_per_slot ON ptm_bookings (tenant_id, slot_id) WHERE status = 'booked';
-- default rule (question Q2): a child has at most one live booking per teacher per meeting day
CREATE UNIQUE INDEX ptm_bookings_one_per_child_teacher ON ptm_bookings (tenant_id, event_id, teacher_user_id, student_id) WHERE status = 'booked';
CREATE INDEX ptm_bookings_student_idx ON ptm_bookings (tenant_id, student_id, created_at DESC);

CREATE TRIGGER ptm_events_updated_at BEFORE UPDATE ON ptm_events FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER ptm_bookings_updated_at BEFORE UPDATE ON ptm_bookings FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE ptm_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE ptm_slots ENABLE ROW LEVEL SECURITY;
ALTER TABLE ptm_bookings ENABLE ROW LEVEL SECURITY;
CREATE POLICY ptm_events_tenant ON ptm_events USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
CREATE POLICY ptm_slots_tenant ON ptm_slots USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
CREATE POLICY ptm_bookings_tenant ON ptm_bookings USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Parents hold slf.*.* (000006); the two booking permissions are also granted by name so a school that narrows the
-- wildcard keeps meeting booking on until it turns it off itself (same pattern as leave requests, 000105).
INSERT INTO role_template_permissions (template_code, permission_code, scope) VALUES
    ('parent', 'slf.ptm_booking.view', 'own_children'), ('parent', 'slf.ptm_booking.create', 'own_children')
ON CONFLICT DO NOTHING;
INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, p.code, 'own_children'
FROM roles r CROSS JOIN (VALUES ('slf.ptm_booking.view'), ('slf.ptm_booking.create')) AS p(code)
WHERE r.template_code = 'parent' AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
