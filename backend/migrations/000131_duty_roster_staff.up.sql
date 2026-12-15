-- Rosters create duty assignments (ACA-09 / ACA-19, founder answers 2026-11-30).
-- duty_roster_staff is the ordered list of staff a roster rotates through. duty_assignments gains roster_id (the roster
-- that generated the row) and edited_by_hand (set when a person changes or deletes a generated row through the API, so
-- regenerating the roster never touches it). Number 000097 was reserved for this change (claim ACA-DUTY2), so it follows
-- other branches' numbers rather than the last number on this stack.

CREATE TABLE duty_roster_staff (
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    roster_id     uuid NOT NULL,
    position      integer NOT NULL CHECK (position BETWEEN 1 AND 50),
    staff_user_id uuid NOT NULL,
    PRIMARY KEY (tenant_id, roster_id, position),
    UNIQUE (tenant_id, roster_id, staff_user_id),
    FOREIGN KEY (tenant_id, roster_id) REFERENCES duty_rosters (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, staff_user_id) REFERENCES users (tenant_id, id)
);
COMMENT ON TABLE duty_roster_staff IS 'The ordered staff a duty roster rotates through; position 1 is first (ACA-09).';
CREATE INDEX duty_roster_staff_user_idx ON duty_roster_staff (tenant_id, staff_user_id);
ALTER TABLE duty_roster_staff ENABLE ROW LEVEL SECURITY;
CREATE POLICY duty_roster_staff_tenant ON duty_roster_staff USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

ALTER TABLE duty_assignments
    ADD COLUMN roster_id uuid,
    ADD COLUMN edited_by_hand boolean NOT NULL DEFAULT false,
    ADD FOREIGN KEY (tenant_id, roster_id) REFERENCES duty_rosters (tenant_id, id);
COMMENT ON COLUMN duty_assignments.roster_id IS 'The roster that generated this assignment; NULL when entered by hand.';
COMMENT ON COLUMN duty_assignments.edited_by_hand IS 'A person changed or deleted this generated assignment; regeneration leaves it alone.';
-- one generated row per roster, day and person, so generating twice (or on two servers at once) adds nothing
CREATE UNIQUE INDEX duty_assignments_roster_day_staff_uq ON duty_assignments (tenant_id, roster_id, duty_date, staff_user_id)
    WHERE deleted_at IS NULL AND roster_id IS NOT NULL;
CREATE INDEX duty_assignments_roster_idx ON duty_assignments (tenant_id, roster_id, duty_date) WHERE roster_id IS NOT NULL;
