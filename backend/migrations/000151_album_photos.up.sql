-- Gallery (COM-01): the photos of an album (COM-02). A photo is a row pointing at a file (FND-17, purpose album_photo)
-- that was uploaded with a signed link and whose real bytes were checked on confirm. Photos show children, so they are
-- served only through 5-minute links after the gallery service has checked the album's audience; every link is audited.
-- Rows are kept when a photo is removed (deleted_at); the file is removed from storage.

DO $$
DECLARE def text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint WHERE conrelid = 'files'::regclass AND conname = 'files_purpose_check';
    IF position('''album_photo''' IN def) = 0 THEN
        ALTER TABLE files DROP CONSTRAINT files_purpose_check;
        EXECUTE 'ALTER TABLE files ADD CONSTRAINT files_purpose_check ' || replace(def, 'ARRAY[', 'ARRAY[''album_photo''::text, ');
    END IF;
END $$;

CREATE TABLE album_photos (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    album_id   uuid NOT NULL,
    file_id    uuid NOT NULL,
    caption    text CHECK (caption IS NULL OR length(caption) <= 200),
    added_at   timestamptz NOT NULL DEFAULT now(),
    added_by   uuid,
    deleted_at timestamptz,
    deleted_by uuid,
    FOREIGN KEY (tenant_id, album_id) REFERENCES albums (tenant_id, id),
    FOREIGN KEY (tenant_id, file_id)  REFERENCES files (tenant_id, id),
    UNIQUE (tenant_id, file_id),
    UNIQUE (tenant_id, id)
);
COMMENT ON TABLE album_photos IS 'A photo in an album (COM-01). The bytes are a files row with purpose album_photo; served only by short links after an audience check.';
CREATE INDEX album_photos_album_idx ON album_photos (tenant_id, album_id, added_at) WHERE deleted_at IS NULL;
ALTER TABLE album_photos ENABLE ROW LEVEL SECURITY;
CREATE POLICY album_photos_tenant ON album_photos USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant());
