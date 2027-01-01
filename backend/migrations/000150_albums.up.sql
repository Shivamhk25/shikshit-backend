-- Albums (COM-02): an album groups the photos of one event (COM-01 gallery fills it). It says who may see it once
-- published: staff only, the staff plus the families of the classes it is about, or the whole school. Albums are
-- numbered by the database, ALB-000001 per institute, with the same counter pattern as attendance registers (000047).
-- Publishing is a state change kept here; children's photos are sensitive, so who sees what is decided by the service
-- (audience, class links, the caller's scope) and every read is audited. The permissions com.albums.* already exist
-- (000007) and the role templates already hold com.*.* (000006).

CREATE TABLE album_counters (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    last_value bigint NOT NULL CHECK (last_value > 0)
);
COMMENT ON TABLE album_counters IS 'Last automatic album number given in each institute. Written only by albums_assign_code().';
ALTER TABLE album_counters ENABLE ROW LEVEL SECURITY;
CREATE POLICY album_counters_tenant ON album_counters USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE albums (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code        text NOT NULL,
    title       text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 150),
    category    text CHECK (category IS NULL OR length(category) <= 60),
    description text CHECK (description IS NULL OR length(description) <= 1000),
    event_name  text CHECK (event_name IS NULL OR length(event_name) <= 150),
    event_date  date NOT NULL,
    ends_on     date,
    venue       text CHECK (venue IS NULL OR length(venue) <= 150),
    audience    text NOT NULL DEFAULT 'staff' CHECK (audience IN ('staff', 'classes', 'institute')),
    tags        text[] NOT NULL DEFAULT '{}' CHECK (cardinality(tags) <= 10),
    state       text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'published')),
    live_on     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid,
    updated_by  uuid,
    deleted_at  timestamptz,
    UNIQUE (tenant_id, id),
    CONSTRAINT albums_dates_ck CHECK (ends_on IS NULL OR ends_on >= event_date),
    CONSTRAINT albums_live_ck CHECK ((state = 'published') = (live_on IS NOT NULL))
);
COMMENT ON TABLE albums IS 'A photo album of one event (COM-02). audience says who sees it once published; class links are in album_classes.';
CREATE UNIQUE INDEX albums_code_uq ON albums (tenant_id, lower(code));
CREATE INDEX albums_event_idx ON albums (tenant_id, event_date DESC) WHERE deleted_at IS NULL;

CREATE FUNCTION albums_assign_code() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    n bigint;
BEGIN
    INSERT INTO album_counters (tenant_id, last_value) VALUES (NEW.tenant_id, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last_value = album_counters.last_value + 1
    RETURNING last_value INTO n;
    NEW.code := 'ALB-' || lpad(n::text, 6, '0');
    RETURN NEW;
END;
$$;
-- live_on is the first time the album was published; it is cleared when the album goes back to draft
CREATE FUNCTION albums_stamp_live_on() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = 'published' THEN
        NEW.live_on := COALESCE(CASE WHEN TG_OP = 'UPDATE' THEN OLD.live_on END, now());
    ELSE
        NEW.live_on := NULL;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER albums_stamp_live_on BEFORE INSERT OR UPDATE ON albums FOR EACH ROW EXECUTE FUNCTION albums_stamp_live_on();
CREATE TRIGGER albums_assign_code BEFORE INSERT ON albums FOR EACH ROW EXECUTE FUNCTION albums_assign_code();
CREATE TRIGGER albums_updated_at BEFORE UPDATE ON albums FOR EACH ROW EXECUTE FUNCTION set_updated_at();
ALTER TABLE albums ENABLE ROW LEVEL SECURITY;
CREATE POLICY albums_tenant ON albums USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());

CREATE TABLE album_classes (
    tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    album_id  uuid NOT NULL,
    class_id  uuid NOT NULL,
    PRIMARY KEY (album_id, class_id),
    FOREIGN KEY (tenant_id, album_id) REFERENCES albums (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, class_id) REFERENCES classes (tenant_id, id)
);
COMMENT ON TABLE album_classes IS 'The classes an album is about (COM-02). Families of students enrolled in these classes see a published album whose audience is classes.';
CREATE INDEX album_classes_class_idx ON album_classes (tenant_id, class_id);
ALTER TABLE album_classes ENABLE ROW LEVEL SECURITY;
CREATE POLICY album_classes_tenant ON album_classes USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
