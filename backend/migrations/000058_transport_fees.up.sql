-- Transport fees (FEE-12): the rates a school charges for transport. A rate is a fixed amount, or an amount per
-- kilometre (charge_type per_km), in paise, billed at a frequency, for a kind of transport and a group of students,
-- between two dates. Billing transport to students needs routes, stops and distances (TRN module); until then these
-- rates are reference data the transport fee types are priced from. Permissions fee.transport_fees.* exist (000007).
CREATE TABLE transport_fee_rates (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code              text NOT NULL CHECK (length(btrim(code)) BETWEEN 1 AND 20),
    charge_type       text NOT NULL CHECK (charge_type IN ('fixed', 'per_km')),
    transport_type    text NOT NULL CHECK (transport_type IN ('bus', 'van', 'auto', 'other')),
    amount            bigint NOT NULL CHECK (amount > 0 AND amount <= 1000000000),
    billing_frequency text NOT NULL CHECK (billing_frequency IN ('once', 'monthly', 'quarterly', 'half_yearly', 'annually')),
    applies_to        text NOT NULL CHECK (applies_to IN ('all', 'new_students', 'existing_students')),
    effective_from    date NOT NULL,
    effective_until   date,
    remarks           text CHECK (remarks IS NULL OR length(remarks) <= 500),
    status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    created_by        uuid,
    updated_by        uuid,
    deleted_at        timestamptz,
    UNIQUE (tenant_id, id),
    CONSTRAINT transport_fee_rates_dates_ck CHECK (effective_until IS NULL OR effective_until >= effective_from)
);
COMMENT ON TABLE transport_fee_rates IS 'Transport fee rates: fixed or per kilometre, in paise (FEE-12).';
CREATE UNIQUE INDEX transport_fee_rates_tenant_code_uq ON transport_fee_rates (tenant_id, lower(code)) WHERE deleted_at IS NULL;
CREATE TRIGGER transport_fee_rates_updated_at BEFORE UPDATE ON transport_fee_rates FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE transport_fee_rates ENABLE ROW LEVEL SECURITY;
CREATE POLICY transport_fee_rates_tenant ON transport_fee_rates USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
