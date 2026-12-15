-- Staff leave (STF-04). PROVISIONAL number: renumber with ops/migration-renumber.sh before merge (decision 0033).
-- staff_leave_types are the kinds of leave a school offers, with an optional yearly allowance in days (NULL = no limit
-- until the school sets one; founder question A-STF04). staff_leave_requests is a staff member's request: it links an
-- approval request of type 'staff.leave' (FND-20). Staff are accounts (users) until HRP staff records exist. The reason
-- can be about health: personal data, every read is audited and it never goes into notifications or the audit trail.

CREATE TABLE staff_leave_types (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    annual_days numeric(5,1) CHECK (annual_days IS NULL OR annual_days BETWEEN 0 AND 366),
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE staff_leave_types IS 'Kinds of staff leave of an institute (STF-04). Default rows (casual, sick, unpaid; no allowance) are added on first use.';
CREATE UNIQUE INDEX staff_leave_types_code_uq ON staff_leave_types (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER staff_leave_types_updated_at BEFORE UPDATE ON staff_leave_types FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE staff_leave_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_leave_types_tenant ON staff_leave_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE staff_leave_requests (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id             uuid NOT NULL,
    leave_type_id       uuid NOT NULL,
    first_day           date NOT NULL,
    last_day            date NOT NULL,
    half_day            boolean NOT NULL DEFAULT false,
    days                numeric(4,1) NOT NULL CHECK (days > 0),
    reason              text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    status              text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'withdrawn')),
    decision_note       text CHECK (decision_note IS NULL OR length(decision_note) <= 1000),
    approval_request_id uuid,
    decided_by          uuid,
    decided_at          timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    deleted_at          timestamptz,
    FOREIGN KEY (tenant_id, user_id) REFERENCES users (tenant_id, id),
    FOREIGN KEY (tenant_id, leave_type_id) REFERENCES staff_leave_types (tenant_id, id),
    FOREIGN KEY (tenant_id, approval_request_id) REFERENCES approval_requests (tenant_id, id),
    FOREIGN KEY (tenant_id, decided_by) REFERENCES users (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT staff_leave_requests_days_ck CHECK (last_day >= first_day AND (NOT half_day OR (first_day = last_day AND days = 0.5)))
);
COMMENT ON TABLE staff_leave_requests IS 'A staff member''s leave request (STF-04) and its outcome; personal data of staff.';
CREATE INDEX staff_leave_requests_user_idx ON staff_leave_requests (tenant_id, user_id, first_day DESC) WHERE deleted_at IS NULL;
CREATE INDEX staff_leave_requests_approval_idx ON staff_leave_requests (tenant_id, approval_request_id);
CREATE TRIGGER staff_leave_requests_updated_at BEFORE UPDATE ON staff_leave_requests FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE staff_leave_requests ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_leave_requests_tenant ON staff_leave_requests USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

-- Permissions stf.my_leave.* and hrp.employee_leaves.* are in the catalog (000007). Every staff template holds stf.*.*
-- with scope self (000006); the explicit grants keep my leave on if a school narrows that wildcard. Parent and Student
-- get nothing. Deciding and the all-staff list need hrp.employee_leaves.edit / .view: Admin and HR manager hold them.
INSERT INTO role_template_permissions (template_code, permission_code, scope)
SELECT t.code, 'stf.my_leave.' || a, 'self'
FROM role_templates t, unnest(ARRAY['view', 'create']) AS a
WHERE t.code NOT IN ('admin', 'parent', 'student')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope)
SELECT r.tenant_id, r.id, 'stf.my_leave.' || a, 'self'
FROM roles r, unnest(ARRAY['view', 'create']) AS a
WHERE r.template_code IS NOT NULL AND r.template_code NOT IN ('admin', 'parent', 'student')
  AND r.deleted_at IS NULL AND NOT r.is_system
ON CONFLICT DO NOTHING;
