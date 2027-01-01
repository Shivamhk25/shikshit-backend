DROP FUNCTION IF EXISTS set_gallery_photos_enabled(boolean);
UPDATE tenants SET settings = settings - 'galleryPhotosEnabled' WHERE settings ? 'galleryPhotosEnabled';
