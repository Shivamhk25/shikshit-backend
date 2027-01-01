DROP TABLE IF EXISTS album_photos;
DELETE FROM files WHERE purpose = 'album_photo';

DO $$
DECLARE def text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint WHERE conrelid = 'files'::regclass AND conname = 'files_purpose_check';
    IF position('''album_photo''' IN def) > 0 THEN
        ALTER TABLE files DROP CONSTRAINT files_purpose_check;
        EXECUTE 'ALTER TABLE files ADD CONSTRAINT files_purpose_check ' || replace(def, '''album_photo''::text, ', '');
    END IF;
END $$;
