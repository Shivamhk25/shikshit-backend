-- Instant messages (COM-04): a short message to an audience, now or later, through the in-app inbox (FND-16) and the
-- email queue (FND-19). Same rules and engine as circulars (000135, decision 0041): draft -> scheduled -> sent, only a
-- draft changes, a sent message is kept; a teacher (class-section scope) writes and sends only to their own class
-- sections. The headline is optional. Templates and attachments wait for the founder (A-69).
-- The permissions com.instant_messages.* are already in the catalog (000007) and granted by the com.*.* templates (000006).

CREATE TABLE instant_messages (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    title         text NOT NULL DEFAULT '' CHECK (length(title) <= 120),
    body          text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 1000),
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
    CONSTRAINT instant_messages_sent_ck CHECK ((status = 'sent') = (sent_at IS NOT NULL)),
    CONSTRAINT instant_messages_audience_ck CHECK ((audience_kind = 'everyone') = (cardinality(audience_ids) = 0)),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE instant_messages IS 'A short message to an audience (COM-04): draft, scheduled or sent. Delivered through notifications and the email queue.';
CREATE INDEX instant_messages_list_idx ON instant_messages (tenant_id, created_at DESC) WHERE deleted_at IS NULL;
CREATE TRIGGER instant_messages_updated_at BEFORE UPDATE ON instant_messages FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE instant_messages ENABLE ROW LEVEL SECURITY;
CREATE POLICY instant_messages_tenant ON instant_messages USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE instant_message_recipients (
    tenant_id  uuid NOT NULL,
    owner_id   uuid NOT NULL,
    user_id    uuid NOT NULL,
    read_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, user_id),
    FOREIGN KEY (tenant_id, owner_id) REFERENCES instant_messages (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, user_id)  REFERENCES users (tenant_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE instant_message_recipients IS 'The people an instant message was delivered to, fixed at delivery time.';
CREATE INDEX instant_message_recipients_user_idx ON instant_message_recipients (tenant_id, user_id, created_at DESC);
ALTER TABLE instant_message_recipients ENABLE ROW LEVEL SECURITY;
CREATE POLICY instant_message_recipients_tenant ON instant_message_recipients USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
