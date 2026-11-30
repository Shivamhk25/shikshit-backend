-- Fee structures (FEE-11): how much each fee type costs for one class in one academic year, in paise (INR). No row
-- means the fee type is not set up for that class. Permissions fee.fee_structures.* exist (000007).
CREATE TABLE fee_structures (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year_id     uuid NOT NULL,
    class_id    uuid NOT NULL,
    fee_type_id uuid NOT NULL,
    amount      bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    FOREIGN KEY (tenant_id, year_id)     REFERENCES academic_years (tenant_id, id),
    FOREIGN KEY (tenant_id, class_id)    REFERENCES classes (tenant_id, id),
    FOREIGN KEY (tenant_id, fee_type_id) REFERENCES fee_types (tenant_id, id),
    UNIQUE (tenant_id, year_id, class_id, fee_type_id)
);
COMMENT ON TABLE fee_structures IS 'The amount (paise) of a fee type for a class in an academic year (FEE-11).';
CREATE INDEX fee_structures_type_idx ON fee_structures (tenant_id, fee_type_id);
CREATE TRIGGER fee_structures_updated_at BEFORE UPDATE ON fee_structures FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE fee_structures ENABLE ROW LEVEL SECURITY;
CREATE POLICY fee_structures_tenant ON fee_structures USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
