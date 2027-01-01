-- Circulars (COM-06): a notice the school sends to a chosen audience. A circular is written as a draft, then published:
-- it is delivered at once or at its send time, through the existing notification inbox (FND-16, channel in_app) and
-- the email queue (FND-19, channel email). Rules kept in the service (CTO defaults, see decision 0041): only a draft can
-- be changed; a sent circular cannot be deleted; a teacher (class-section scope) writes and sees only circulars for
-- their own class sections. The permissions com.circulars.* are already in the catalog (000007); Principal and
-- Registrar hold com.*.* school-wide and the Teacher template holds it for class sections (000006).
-- The audience is a list of role ids or class-section mapping ids (audience_ids), checked by the service inside the
-- institute's transaction, as report_card_templates.term_ids is (an array has no foreign key; a child table would be
-- written after the row is read back, so the API answer and the audit snapshot would miss it). The people a circular
-- reached are stored in circular_recipients when it is delivered, so who was told does not change when roles or class
-- sections change later.

CREATE TABLE circulars (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    title         text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 120),
    body          text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 5000),
    summary       text CHECK (summary IS NULL OR length(summary) <= 200),
    importance    text NOT NULL DEFAULT 'normal' CHECK (importance IN ('normal', 'important', 'urgent')),
    send_at       timestamptz,
    channels      text[] NOT NULL CHECK (cardinality(channels) BETWEEN 1 AND 2 AND channels <@ ARRAY['in_app', 'email']),
    audience_kind text NOT NULL CHECK (audience_kind IN ('everyone', 'roles', 'class_sections')),
    audience_ids  uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(audience_ids) <= 200),
    status        text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'scheduled', 'sent')),
    sent_at       timestamptz,
    reached_count integer NOT NULL DEFAULT 0 CHECK (reached_count >= 0),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    uuid,
    updated_by    uuid,
    deleted_at    timestamptz,
    CONSTRAINT circulars_sent_ck CHECK ((status = 'sent') = (sent_at IS NOT NULL)),
    CONSTRAINT circulars_audience_ck CHECK ((audience_kind = 'everyone') = (cardinality(audience_ids) = 0)),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE circulars IS 'A notice to an audience (COM-06): draft, scheduled or sent. Delivered through notifications and the email queue.';
CREATE INDEX circulars_list_idx ON circulars (tenant_id, created_at DESC) WHERE deleted_at IS NULL;
CREATE TRIGGER circulars_updated_at BEFORE UPDATE ON circulars FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE circulars ENABLE ROW LEVEL SECURITY;
CREATE POLICY circulars_tenant ON circulars USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE circular_recipients (
    tenant_id  uuid NOT NULL,
    owner_id   uuid NOT NULL,
    user_id    uuid NOT NULL,
    read_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, user_id),
    FOREIGN KEY (tenant_id, owner_id) REFERENCES circulars (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, user_id)  REFERENCES users (tenant_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE circular_recipients IS 'The people a circular was delivered to, fixed at delivery time. read_at is set when the person opens it.';
CREATE INDEX circular_recipients_user_idx ON circular_recipients (tenant_id, user_id, created_at DESC);
ALTER TABLE circular_recipients ENABLE ROW LEVEL SECURITY;
CREATE POLICY circular_recipients_tenant ON circular_recipients USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
