-- Concession types (FEE-08), fee schedules (FEE-13) and late fee rules (FEE-14).
-- Money is stored in paise (integer minor units, currency INR); a percentage in basis points (1/100 of a percent,
-- so 12.5% is 1250). Permissions fee.concession_types.*, fee.fee_schedules.* and fee.late_fee_rules.* exist (000007).

CREATE TABLE concession_types (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code          text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    name          text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    value_type    text NOT NULL CHECK (value_type IN ('fixed', 'percentage')),
    -- paise when fixed, basis points when percentage
    default_value bigint NOT NULL CHECK (default_value >= 0),
    rte_only      boolean NOT NULL DEFAULT false,
    description   text CHECK (description IS NULL OR length(description) <= 500),
    status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    UNIQUE (tenant_id, id),
    CONSTRAINT concession_types_percent_ck CHECK (value_type <> 'percentage' OR default_value <= 10000)
);
COMMENT ON TABLE concession_types IS 'Kinds of fee reduction, a fixed amount (paise) or a percentage (basis points) (FEE-08).';
CREATE UNIQUE INDEX concession_types_tenant_code_uq ON concession_types (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER concession_types_updated_at BEFORE UPDATE ON concession_types FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE concession_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY concession_types_tenant ON concession_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE fee_schedules (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year_id    uuid NOT NULL,
    name       text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    start_date date NOT NULL,
    end_date   date NOT NULL,
    due_date   date NOT NULL,
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_by uuid,
    updated_by uuid,
    deleted_at timestamptz,
    FOREIGN KEY (tenant_id, year_id) REFERENCES academic_years (tenant_id, id),
    UNIQUE (tenant_id, id),
    CONSTRAINT fee_schedules_dates_ck CHECK (start_date <= end_date AND due_date BETWEEN start_date AND end_date)
);
COMMENT ON TABLE fee_schedules IS 'A billing period of an academic year with its due date and the fee types billed in it (FEE-13).';
CREATE INDEX fee_schedules_year_idx ON fee_schedules (tenant_id, year_id, start_date) WHERE deleted_at IS NULL;
CREATE TRIGGER fee_schedules_updated_at BEFORE UPDATE ON fee_schedules FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE fee_schedules ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_schedules_tenant ON fee_schedules USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE fee_schedule_fee_types (
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    schedule_id uuid NOT NULL,
    fee_type_id uuid NOT NULL,
    PRIMARY KEY (tenant_id, schedule_id, fee_type_id),
    FOREIGN KEY (tenant_id, schedule_id) REFERENCES fee_schedules (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, fee_type_id) REFERENCES fee_types (tenant_id, id)
);
CREATE INDEX fee_schedule_fee_types_type_idx ON fee_schedule_fee_types (tenant_id, fee_type_id);
ALTER TABLE fee_schedule_fee_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_schedule_fee_types_tenant ON fee_schedule_fee_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE late_fee_rules (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code           text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    days_after_due integer NOT NULL CHECK (days_after_due BETWEEN 1 AND 365),
    value_type     text NOT NULL CHECK (value_type IN ('fixed', 'percentage')),
    -- paise when fixed, basis points when percentage
    value          bigint NOT NULL CHECK (value > 0),
    -- the most this rule may add, in paise; none = no cap
    max_cap        bigint CHECK (max_cap IS NULL OR max_cap > 0),
    description    text CHECK (description IS NULL OR length(description) <= 500),
    status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    created_by     uuid,
    updated_by     uuid,
    deleted_at     timestamptz,
    UNIQUE (tenant_id, id),
    CONSTRAINT late_fee_rules_percent_ck CHECK (value_type <> 'percentage' OR value <= 10000)
);
COMMENT ON TABLE late_fee_rules IS 'A late fee added when a due is still unpaid some days after its due date (FEE-14).';
CREATE UNIQUE INDEX late_fee_rules_tenant_code_uq ON late_fee_rules (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER late_fee_rules_updated_at BEFORE UPDATE ON late_fee_rules FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE late_fee_rules ENABLE ROW LEVEL SECURITY;
CREATE POLICY late_fee_rules_tenant ON late_fee_rules USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE late_fee_rule_fee_types (
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    rule_id     uuid NOT NULL,
    fee_type_id uuid NOT NULL,
    PRIMARY KEY (tenant_id, rule_id, fee_type_id),
    FOREIGN KEY (tenant_id, rule_id) REFERENCES late_fee_rules (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, fee_type_id) REFERENCES fee_types (tenant_id, id)
);
CREATE INDEX late_fee_rule_fee_types_type_idx ON late_fee_rule_fee_types (tenant_id, fee_type_id);
ALTER TABLE late_fee_rule_fee_types ENABLE ROW LEVEL SECURITY;
CREATE POLICY late_fee_rule_fee_types_tenant ON late_fee_rule_fee_types USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
