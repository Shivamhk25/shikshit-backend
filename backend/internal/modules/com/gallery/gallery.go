// Package gallery implements COM-01 Gallery: the photos of the albums (COM-02), and who may look at them. Photos show
// children, so (CTO defaults, decision 0040, APPROVALS A-61 to A-66):
//   - what a caller sees depends on who they are (Viewer): school-wide roles see every album; a teacher the albums
//     albums.TeacherCond allows; a parent or student the published albums for everyone or for the class their child
//     (or they) are enrolled in; any other caller nothing. An album outside the view answers ErrNotFound;
//   - photos are never served by the API. A link lasts 5 minutes, pins the content type, may not be cached (private,
//     no-store) and is shown inline. Every album opened is audited with its photo count; the links taken from it are
//     audited once for each person and album in a 5-minute window;
//   - photos are added with the signed-link flow of FND-17, but the uploaded file is never kept: on confirm the server
//     reads it, decodes it, and writes a clean copy (pixels only, so no EXIF location or camera data) and a thumbnail
//     to new object keys, then removes the original. A file that does not decode is rejected and removed. JPEG and
//     PNG only (WebP cannot be decoded with the libraries we have), at most 10 MB, at most 200 photos an album. There
//     is still no virus scan (A-66);
//   - photos are off until the school turns them on (tenants.settings.galleryPhotosEnabled, migration 000152): while
//     off, viewing the gallery and adding photos answer 403 gallery_disabled, for every role, whether or not the
//     Communication module is on. Removing photos stays possible;
//   - adding and removing photos follows who may change the album: a teacher only their own albums.
package gallery

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/albums"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/files"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/storage"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Limits.
const (
	MaxPhotoSize   = 10 << 20
	MaxPhotos      = 200
	uploadWindow   = files.UploadTTL + time.Minute
	maxCaptionRune = 200
)

// PhotoTypes are the types a photo may have. WebP is not here: it cannot be decoded, so it cannot be re-encoded clean.
var PhotoTypes = []string{"image/jpeg", "image/png"}

var (
	// ErrNotFound is returned for an album or photo the caller may not see, or that does not exist.
	ErrNotFound = resource.ErrNotFound
	// ErrNotAllowed is returned for a type or size photos do not accept; shown to the user.
	ErrNotAllowed = errors.New("Upload a JPEG or PNG photo of at most 10 MB.")
	// ErrBadUpload is returned when the uploaded bytes are not what was asked for, or nothing was uploaded.
	ErrBadUpload = errors.New("The upload did not arrive, or it is not a JPEG or PNG photo of at most 10 MB that can be opened. Try again.")
	// ErrDisabled is returned while the school has not turned photos on.
	ErrDisabled = errors.New("Photo albums are switched off for this school.")
	// ErrUnsupportedStore is returned when the configured storage cannot read objects or sign private links (a wiring bug).
	ErrUnsupportedStore = errors.New("gallery: the storage does not support photos")
	// ErrAlbumFull is returned when an album already holds MaxPhotos.
	ErrAlbumFull = resource.ConflictError{Code: "album_full", Message: "An album holds at most 200 photos."}
)

// Kinds of viewer.
const (
	KindManager = "manager" // a school-wide grant: every album
	KindTeacher = "teacher" // limited to class sections
	KindFamily  = "family"  // a parent or student account
	KindNone    = ""        // anything else sees nothing
)

// Viewer is who is looking. The API builds it from the caller's access; the service trusts it.
type Viewer struct {
	UserID   string
	Kind     string
	Sections []string // the class-section mappings of a teacher
}

// Album is an album in the grid.
type Album struct {
	ID, Code, Title            string
	Category, EventName        *string
	EventDate                  string
	EndsOn, Venue, Description *string
	ClassNames                 []string
	PhotoCount                 int
	CoverPhotoID               *string
	State                      string
}

// Photo is one photo.
type Photo struct {
	ID, AlbumID string
	Caption     *string
	ContentType string
	SizeBytes   int64
	AddedAt     time.Time
	AddedByName *string
}

// Detail is an album with its photos.
type Detail struct {
	Album
	Photos []Photo
}

// Link is a short-lived link to one photo.
type Link struct {
	URL, ContentType string
	ExpiresAt        time.Time
}

// Upload is what the client needs to send the bytes.
type Upload = files.Upload

// Service reads the gallery and keeps photos.
type Service struct {
	DB    tenancy.Beginner
	Store storage.Store
	Now   func() time.Time
}

// Settings is the school's photo switch.
type Settings struct{ PhotosEnabled bool }

func enabledIn(ctx context.Context, tx pgx.Tx) (bool, error) {
	var on bool
	err := tx.QueryRow(ctx, `SELECT COALESCE((settings->>'galleryPhotosEnabled')::boolean, false) FROM tenants WHERE id = app_current_tenant()`).Scan(&on)
	return on, err
}

// requireEnabled returns ErrDisabled while the school has not turned photos on. Must run inside the transaction.
func requireEnabled(ctx context.Context, tx pgx.Tx) error {
	on, err := enabledIn(ctx, tx)
	if err != nil {
		return err
	}
	if !on {
		return ErrDisabled
	}
	return nil
}

// Settings returns the school's photo switch.
func (s Service) Settings(ctx context.Context) (Settings, error) {
	var st Settings
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		st.PhotosEnabled, err = enabledIn(ctx, tx)
		return err
	})
	return st, err
}

// SetPhotosEnabled turns photos on or off for the school. Who may call it is decided by the API.
func (s Service) SetPhotosEnabled(ctx context.Context, a audit.Actor, on bool) (Settings, error) {
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		before, err := enabledIn(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT set_gallery_photos_enabled($1)`, on); err != nil {
			return err
		}
		if before == on {
			return nil
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "gallery_settings.photos_enabled", ResourceType: "institute",
			Before: map[string]any{"photosEnabled": before}, After: map[string]any{"photosEnabled": on}})
	})
	return Settings{PhotosEnabled: on}, err
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// family is what a parent or student account may see: published albums for everyone, and published albums for classes
// where the account's own record, or a child a linked guardian may see, is enrolled in that class in the academic year
// the event took place in (albums.event_date inside the year's dates). Enrolment in a later year does not show earlier
// years' photos to a new family, and a student promoted on no longer sees the old class's album. An event that falls in
// no academic year is seen by staff only.
const family = `(state = 'published' AND (audience = 'institute' OR (audience = 'classes' AND EXISTS (
	SELECT 1 FROM album_classes ac WHERE ac.tenant_id = albums.tenant_id AND ac.album_id = albums.id AND ac.class_id IN (
		SELECT se.class_id FROM student_enrollments se WHERE se.tenant_id = albums.tenant_id AND se.status = 'enrolled' AND se.deleted_at IS NULL
		AND EXISTS (SELECT 1 FROM academic_years y WHERE y.tenant_id = se.tenant_id AND y.id = se.year_id AND y.deleted_at IS NULL
			AND albums.event_date BETWEEN y.start_date AND y.end_date)
		AND ` + `%s` + `)))))`

// cond is the SQL a viewer's albums must satisfy, with "?" placeholders.
func (v Viewer) cond() resource.Cond {
	switch v.Kind {
	case KindManager:
		return resource.Cond{SQL: "true"}
	case KindTeacher:
		return albums.TeacherCond(v.UserID, v.Sections)
	case KindFamily:
		return resource.Cond{SQL: strings.Replace(family, "%s", stuscope.SelfOrChildOfAccount("se.student_id", "?"), 1), Args: []any{v.UserID, v.UserID}}
	}
	return resource.Cond{SQL: "false"}
}

// bind numbers the "?" placeholders of c from next, returning the SQL and the arguments to append.
func bind(c resource.Cond, next int) (string, int) {
	sql := c.SQL
	for range c.Args {
		sql = strings.Replace(sql, "?", "$"+strconv.Itoa(next), 1)
		next++
	}
	return sql, next
}

const albumColumns = `id::text, code, title, category, event_name, event_date::text, ends_on::text, venue, description,
	ARRAY(SELECT c.name FROM album_classes ac JOIN classes c ON c.tenant_id = ac.tenant_id AND c.id = ac.class_id
		WHERE ac.tenant_id = albums.tenant_id AND ac.album_id = albums.id ORDER BY c.name, c.id),
	` + albums.PhotoCountExpr + `,
	(SELECT p.id::text FROM album_photos p WHERE p.tenant_id = albums.tenant_id AND p.album_id = albums.id AND p.deleted_at IS NULL ORDER BY p.added_at, p.id LIMIT 1),
	state`

func scanAlbum(r pgx.Row, extra ...any) (Album, error) {
	var a Album
	err := r.Scan(append([]any{&a.ID, &a.Code, &a.Title, &a.Category, &a.EventName, &a.EventDate, &a.EndsOn, &a.Venue, &a.Description,
		&a.ClassNames, &a.PhotoCount, &a.CoverPhotoID, &a.State}, extra...)...)
	return a, err
}

// List returns the published albums the viewer may see, latest event first. The read is audited without the search text.
func (s Service) List(ctx context.Context, a audit.Actor, v Viewer, q crud.ListQuery, category string) (crud.Page[Album], error) {
	page := crud.Page[Album]{Items: []Album{}, Page: q.Page, Size: q.Size}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := requireEnabled(ctx, tx); err != nil {
			return err
		}
		vis := v.cond()
		args := append([]any{}, vis.Args...)
		visSQL, next := bind(vis, 1)
		where := "deleted_at IS NULL AND state = 'published' AND " + visSQL
		if q.Search != "" {
			args = append(args, crud.LikePattern(q.Search))
			p := "$" + strconv.Itoa(next)
			where += ` AND (title ILIKE ` + p + ` ESCAPE '\' OR event_name ILIKE ` + p + ` ESCAPE '\' OR category ILIKE ` + p + ` ESCAPE '\' OR venue ILIKE ` + p +
				` ESCAPE '\' OR description ILIKE ` + p + ` ESCAPE '\' OR array_to_string(tags, ' ') ILIKE ` + p + ` ESCAPE '\')`
			next++
		}
		if category != "" {
			args = append(args, category)
			where += " AND lower(category) = lower($" + strconv.Itoa(next) + ")"
			next++
		}
		args = append(args, q.Size, q.Offset())
		rows, err := tx.Query(ctx, `SELECT `+albumColumns+`, count(*) OVER() FROM albums WHERE `+where+
			` ORDER BY albums.event_date DESC, albums.id LIMIT $`+strconv.Itoa(next)+` OFFSET $`+strconv.Itoa(next+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			al, err := scanAlbum(rows, &page.Total)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, al)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.Record(ctx, tx, a, audit.Entry{Action: "gallery.list", ResourceType: "album",
			After: map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "category": category != ""}})
	})
	return page, err
}

// visibleAlbum returns the album if the viewer may see it. Must run inside the transaction.
func visibleAlbum(ctx context.Context, tx pgx.Tx, v Viewer, albumID string) (Album, error) {
	if _, err := uuid.Parse(albumID); err != nil {
		return Album{}, ErrNotFound
	}
	vis := v.cond()
	sql, _ := bind(vis, 2)
	al, err := scanAlbum(tx.QueryRow(ctx, `SELECT `+albumColumns+` FROM albums WHERE id = $1::uuid AND deleted_at IS NULL AND `+sql, append([]any{albumID}, vis.Args...)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return al, ErrNotFound
	}
	return al, err
}

const photoColumns = `p.id::text, p.album_id::text, p.caption, f.content_type, f.size_bytes, p.added_at,
	(SELECT u.display_name FROM users u WHERE u.tenant_id = p.tenant_id AND u.id = p.added_by)`

const photoFrom = ` FROM album_photos p JOIN files f ON f.tenant_id = p.tenant_id AND f.id = p.file_id AND f.status = 'ready'`

func scanPhoto(r pgx.Row) (Photo, error) {
	var p Photo
	err := r.Scan(&p.ID, &p.AlbumID, &p.Caption, &p.ContentType, &p.SizeBytes, &p.AddedAt, &p.AddedByName)
	return p, err
}

// Get returns an album the viewer may see with its photos, and records that it was opened.
func (s Service) Get(ctx context.Context, a audit.Actor, v Viewer, albumID string) (Detail, error) {
	var out Detail
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := requireEnabled(ctx, tx); err != nil {
			return err
		}
		al, err := visibleAlbum(ctx, tx, v, albumID)
		if err != nil {
			return err
		}
		out = Detail{Album: al, Photos: []Photo{}}
		rows, err := tx.Query(ctx, `SELECT `+photoColumns+photoFrom+` WHERE p.album_id = $1::uuid AND p.deleted_at IS NULL ORDER BY p.added_at, p.id`, albumID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPhoto(rows)
			if err != nil {
				return err
			}
			out.Photos = append(out.Photos, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.Record(ctx, tx, a, audit.Entry{Action: "gallery.view", ResourceType: "album", ResourceID: albumID,
			After: map[string]any{"photos": len(out.Photos)}})
	})
	return out, err
}

// ThumbSuffix is added to a photo's object key for its thumbnail.
const ThumbSuffix = albums.ThumbSuffix

// PhotoLink returns a 5-minute link to one photo of an album the viewer may see (or to its thumbnail). Links may not be
// cached. Audit: the first link a person takes from an album in a 5-minute window is recorded; the album opening
// records how many photos it showed, so a gallery page is one row and not one row for each picture.
func (s Service) PhotoLink(ctx context.Context, a audit.Actor, v Viewer, albumID, photoID string, thumbnail bool) (Link, error) {
	if _, err := uuid.Parse(photoID); err != nil {
		return Link{}, ErrNotFound
	}
	priv, ok := s.Store.(storage.PrivateStore)
	if !ok {
		return Link{}, ErrUnsupportedStore
	}
	var key, contentType string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := requireEnabled(ctx, tx); err != nil {
			return err
		}
		if _, err := visibleAlbum(ctx, tx, v, albumID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT f.object_key, f.content_type`+photoFrom+` WHERE p.id = $1::uuid AND p.album_id = $2::uuid AND p.deleted_at IS NULL`,
			photoID, albumID).Scan(&key, &contentType)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var recent bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE tenant_id = app_current_tenant() AND resource_type = 'album'
			AND resource_id = $1 AND action = 'gallery.photo_link' AND actor_id = NULLIF($2, '')::uuid AND occurred_at > now() - make_interval(secs => $3))`,
			albumID, a.UserID, files.DownloadTTL.Seconds()).Scan(&recent); err != nil {
			return err
		}
		if recent {
			return nil
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "gallery.photo_link", ResourceType: "album", ResourceID: albumID,
			After: map[string]any{"photoId": photoID, "windowSeconds": int(files.DownloadTTL.Seconds())}})
	})
	if err != nil {
		return Link{}, err
	}
	if thumbnail {
		key, contentType = key+ThumbSuffix, "image/jpeg"
	}
	u, err := priv.PresignGetPrivate(ctx, key, contentType, files.DownloadTTL)
	if err != nil {
		return Link{}, err
	}
	return Link{URL: u, ContentType: contentType, ExpiresAt: s.now().Add(files.DownloadTTL)}, nil
}

func photoKey(tenantID, albumID, fileID string) string {
	return "t/" + tenantID + "/album_photo/" + albumID + "/" + fileID
}

func allows(contentType string, size int64) bool {
	if size <= 0 || size > MaxPhotoSize {
		return false
	}
	for _, t := range PhotoTypes {
		if t == contentType {
			return true
		}
	}
	return false
}

// sniff returns the image type the first bytes show, or "" for anything else (HTML, SVG, GIF, WebP, scripts, archives).
func sniff(head []byte) string {
	if t := http.DetectContentType(head); t == "image/jpeg" || t == "image/png" {
		return t
	}
	return ""
}

// editable checks the album exists and the caller may change it (a teacher only their own), inside the transaction.
func editable(ctx context.Context, tx pgx.Tx, a audit.Actor, albumID string) (context.Context, error) {
	ctx = albums.WithActor(ctx, a)
	if _, err := uuid.Parse(albumID); err != nil {
		return ctx, ErrNotFound
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM albums WHERE id = $1::uuid AND deleted_at IS NULL`, albumID).Scan(&n); err != nil {
		return ctx, err
	}
	if n == 0 {
		return ctx, ErrNotFound
	}
	return ctx, albums.OwnerOnly(ctx, tx, albumID)
}

// BeginUpload records a pending upload for the album and returns the signed link to send it to.
func (s Service) BeginUpload(ctx context.Context, a audit.Actor, albumID, contentType string, size int64) (Upload, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Upload{}, tenancy.ErrNoTenant
	}
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	if !allows(contentType, size) {
		return Upload{}, ErrNotAllowed
	}
	id := uuid.NewString()
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := requireEnabled(ctx, tx); err != nil {
			return err
		}
		if _, err := editable(ctx, tx, a, albumID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO files (id, tenant_id, purpose, subject_id, object_key, content_type, size_bytes, created_by)
			VALUES ($1::uuid, $2::uuid, 'album_photo', $3::uuid, $4, $5, $6, NULLIF($7, '')::uuid)`,
			id, t.ID, albumID, photoKey(t.ID, albumID, id), contentType, size, a.UserID)
		return err
	})
	if err != nil {
		return Upload{}, err
	}
	u, headers, err := s.Store.PresignPut(ctx, photoKey(t.ID, albumID, id), contentType, files.UploadTTL)
	if err != nil {
		return Upload{}, err
	}
	return Upload{FileID: id, URL: u, Headers: headers, ExpiresAt: s.now().Add(files.UploadTTL)}, nil
}

// AddPhoto reads the uploaded file back, and if it is a JPEG or PNG that decodes, stores a clean copy of it (and a
// thumbnail) under new object keys and adds that to the album. The uploaded original is removed, so what the signed
// upload link wrote is never what is served, and the link cannot be used again to swap the photo. Only the account that
// started the upload may confirm it, for the same album, within the upload window. A file that fails is marked
// rejected and removed from storage.
func (s Service) AddPhoto(ctx context.Context, a audit.Actor, albumID, fileID string, caption *string) (Photo, error) {
	caption = crud.TrimPtr(caption)
	if caption != nil && utf8.RuneCountInString(*caption) > maxCaptionRune {
		return Photo{}, crud.FieldErrors{{Field: "caption", Code: "too_long", Message: "A caption can be at most 200 characters."}}
	}
	if _, err := uuid.Parse(fileID); err != nil {
		return Photo{}, ErrNotFound
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Photo{}, tenancy.ErrNoTenant
	}
	reader, okR := s.Store.(storage.ObjectReader)
	writer, okW := s.Store.(storage.ObjectWriter)
	if !okR || !okW {
		return Photo{}, ErrUnsupportedStore
	}
	var (
		key, declared string
		rejected      bool
		written       []string // the clean copy and thumbnail, removed again if the transaction fails
		out           Photo
	)
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		written, rejected = nil, false
		if err := requireEnabled(ctx, tx); err != nil {
			return err
		}
		if _, err := editable(ctx, tx, a, albumID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT object_key, content_type FROM files
			WHERE id = $1::uuid AND purpose = 'album_photo' AND subject_id = $2::uuid AND status = 'pending'
			  AND created_by IS NOT DISTINCT FROM NULLIF($3, '')::uuid AND created_at > $4 FOR UPDATE`,
			fileID, albumID, a.UserID, s.now().Add(-uploadWindow)).Scan(&key, &declared)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// the album row is locked so two confirmations cannot both pass the count
		var n int
		if err := tx.QueryRow(ctx, `WITH l AS (SELECT id FROM albums WHERE id = $1::uuid FOR UPDATE)
			SELECT count(*) FROM album_photos WHERE album_id = $1::uuid AND deleted_at IS NULL AND EXISTS (SELECT 1 FROM l)`, albumID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxPhotos {
			return ErrAlbumFull
		}
		reject := func() error {
			rejected = true
			_, err := tx.Exec(ctx, `UPDATE files SET status = 'rejected' WHERE id = $1::uuid`, fileID)
			return err
		}
		data, gerr := reader.Get(ctx, key, MaxPhotoSize)
		if errors.Is(gerr, storage.ErrNotFound) || errors.Is(gerr, storage.ErrTooLarge) {
			return reject()
		}
		if gerr != nil {
			return gerr
		}
		head := data
		if len(head) > 512 {
			head = head[:512]
		}
		var c cleaned
		if sniff(head) != declared || !allows(declared, int64(len(data))) {
			return reject()
		}
		if c, err = clean(data); err != nil {
			return reject()
		}
		newKey := photoKey(t.ID, albumID, uuid.NewString())
		for _, o := range []struct {
			key, contentType string
			body             []byte
		}{{newKey, c.ContentType, c.Data}, {newKey + ThumbSuffix, "image/jpeg", c.Thumb}} {
			written = append(written, o.key)
			if err := writer.Put(ctx, o.key, o.contentType, o.body); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE files SET status = 'ready', object_key = $2, content_type = $3, size_bytes = $4, ready_at = now() WHERE id = $1::uuid`,
			fileID, newKey, c.ContentType, len(c.Data)); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO album_photos (tenant_id, album_id, file_id, caption, added_by)
			VALUES (app_current_tenant(), $1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid) RETURNING id::text`, albumID, fileID, caption, a.UserID).Scan(&id); err != nil {
			return err
		}
		if out, err = scanPhoto(tx.QueryRow(ctx, `SELECT `+photoColumns+photoFrom+` WHERE p.id = $1::uuid`, id)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "album_photos.add", ResourceType: "album_photo", ResourceID: id, After: map[string]string{"albumId": albumID, "fileId": fileID}})
	})
	if err != nil {
		for _, k := range written { // the transaction did not commit, so nothing points at the copies
			_ = s.Store.Remove(ctx, k)
		}
		return Photo{}, err
	}
	_ = s.Store.Remove(ctx, key) // the original: rejected, or replaced by the clean copy
	if rejected {
		return Photo{}, ErrBadUpload
	}
	return out, nil
}

// DeletePhoto removes a photo: the row is kept as history (soft delete) and the files are removed from storage.
func (s Service) DeletePhoto(ctx context.Context, a audit.Actor, albumID, photoID string) error {
	if _, err := uuid.Parse(photoID); err != nil {
		return ErrNotFound
	}
	var key string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := editable(ctx, tx, a, albumID); err != nil {
			return err
		}
		var fileID string
		err := tx.QueryRow(ctx, `SELECT p.file_id::text, f.object_key FROM album_photos p JOIN files f ON f.tenant_id = p.tenant_id AND f.id = p.file_id
			WHERE p.id = $1::uuid AND p.album_id = $2::uuid AND p.deleted_at IS NULL FOR UPDATE OF p`, photoID, albumID).Scan(&fileID, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE album_photos SET deleted_at = now(), deleted_by = NULLIF($2, '')::uuid WHERE id = $1::uuid`, photoID, a.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE files SET status = 'deleted', deleted_at = now() WHERE id = $1::uuid`, fileID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "album_photos.delete", ResourceType: "album_photo", ResourceID: photoID, Before: map[string]string{"albumId": albumID, "fileId": fileID}})
	})
	if err != nil {
		return err
	}
	// the row is already retired; a leftover object is private and its name unguessable
	_ = s.Store.Remove(ctx, key)
	_ = s.Store.Remove(ctx, key+ThumbSuffix)
	return nil
}
