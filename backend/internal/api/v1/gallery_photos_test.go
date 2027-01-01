package apiv1_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	stdjpeg "image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/storage"
)

// Get makes the fake store a storage.ObjectReader, like the real one.
func (f *fakeStore) Get(_ context.Context, key string, max int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	if int64(len(b)) > max {
		return nil, storage.ErrTooLarge
	}
	return b, nil
}

// PresignGetPrivate makes the fake store a storage.PrivateStore, like the real one.
func (f *fakeStore) PresignGetPrivate(_ context.Context, key, contentType string, ttl time.Duration) (string, error) {
	return "https://storage.test/" + key + "?op=get&ct=" + url.QueryEscape(contentType) + "&cc=" + url.QueryEscape("private, no-store") + "&cd=inline&ttl=" + ttl.String(), nil
}

func (f *fakeStore) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.objects[key]
	return ok
}

func (f *fakeStore) get(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objects[key]
}

// testImage is a w x h picture that is not one flat colour.
func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 120, 255})
		}
	}
	return img
}

// photoJPEG is a small real JPEG without metadata.
var photoJPEG = func() []byte {
	var b bytes.Buffer
	if err := stdjpeg.Encode(&b, testImage(64, 48), nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}()

const secretMark = "SECRETMARK-12.9716N-77.5946E"

// jpegWithMetadata is a JPEG carrying what a phone writes: an EXIF segment with orientation 6 (rotate 90 degrees), a
// description and a GPS block holding secretMark, and a comment segment holding it too.
func jpegWithMetadata(t *testing.T, w, h int) []byte {
	t.Helper()
	var plain bytes.Buffer
	if err := stdjpeg.Encode(&plain, testImage(w, h), nil); err != nil {
		t.Fatal(err)
	}
	desc := []byte(secretMark + "\x00")
	const ifd0Len = 2 + 3*12 + 4
	descOff := 8 + ifd0Len
	gpsOff := descOff + len(desc)
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08")
	be := binary.BigEndian
	u16 := func(v uint16) []byte { return be.AppendUint16(nil, v) }
	u32 := func(v uint32) []byte { return be.AppendUint32(nil, v) }
	entry := func(tag, typ uint16, count uint32, val []byte) []byte {
		return append(append(append(u16(tag), u16(typ)...), u32(count)...), val...)
	}
	tiff = append(tiff, u16(3)...)
	tiff = append(tiff, entry(0x010E, 2, uint32(len(desc)), u32(uint32(descOff)))...)
	tiff = append(tiff, entry(0x0112, 3, 1, []byte{0, 6, 0, 0})...)
	tiff = append(tiff, entry(0x8825, 4, 1, u32(uint32(gpsOff)))...)
	tiff = append(tiff, u32(0)...)
	tiff = append(tiff, desc...)
	tiff = append(tiff, u16(1)...)
	tiff = append(tiff, entry(0x0001, 2, 2, []byte("N\x00\x00\x00"))...)
	tiff = append(tiff, u32(0)...)
	seg := func(marker byte, body []byte) []byte {
		return append(append([]byte{0xFF, marker}, u16(uint16(len(body)+2))...), body...)
	}
	out := append([]byte{}, plain.Bytes()[:2]...) // SOI
	out = append(out, seg(0xE1, append([]byte("Exif\x00\x00"), tiff...))...)
	out = append(out, seg(0xFE, []byte(secretMark))...)
	return append(out, plain.Bytes()[2:]...)
}

// pngWithText is a PNG with a tEXt chunk holding secretMark right after the header.
func pngWithText(t *testing.T) []byte {
	t.Helper()
	var plain bytes.Buffer
	if err := png.Encode(&plain, testImage(30, 20)); err != nil {
		t.Fatal(err)
	}
	b := plain.Bytes()
	body := []byte("Comment\x00" + secretMark)
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	chunk = append(chunk, []byte("tEXt")...)
	chunk = append(chunk, body...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(append([]byte("tEXt"), body...)))
	const afterIHDR = 8 + 25
	return append(append(append([]byte{}, b[:afterIHDR]...), chunk...), b[afterIHDR:]...)
}

// galleryEnv is a school with photos switched on, one academic year (diary setup), an Admin, and helpers.
type galleryEnv struct {
	s    accessStack
	boss string
	x    diarySetup
	t    *testing.T
}

func newGalleryEnv(t *testing.T, enable bool) galleryEnv {
	t.Helper()
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	e := galleryEnv{s: s, boss: boss, x: newDiarySetup(t, s, boss), t: t}
	if enable {
		if r := s.call("PUT", "/gallery-settings", boss, `{"photosEnabled":true}`); r.Code != http.StatusOK {
			t.Fatalf("turn photos on = %d %s", r.Code, r.Body)
		}
	}
	return e
}

func (e galleryEnv) mk(path, body string) string {
	e.t.Helper()
	r := e.s.call("POST", path, e.boss, body)
	if r.Code != http.StatusCreated {
		e.t.Fatalf("setup %s = %d %s", path, r.Code, r.Body)
	}
	return decode[idBody](e.t, r).ID
}

func (e galleryEnv) album(title, audience, date string, classIDs ...string) string {
	e.t.Helper()
	return e.mk("/albums", albumJSONOn(date, title, audience, "published", classIDs...))
}

// upload plays the client: signed link, its PUT, confirm. It returns the confirm's response and the upload.
func (e galleryEnv) upload(albumID string, body []byte, contentType string) (int, string, uploadOut) {
	e.t.Helper()
	r := e.s.call("POST", "/albums/"+albumID+"/photos/upload", e.boss, fmt.Sprintf(`{"contentType":%q,"sizeBytes":%d}`, contentType, len(body)))
	if r.Code != http.StatusCreated {
		return r.Code, r.Body.String(), uploadOut{}
	}
	up := decode[uploadOut](e.t, r)
	e.s.store.put(e.t, up.UploadURL, body)
	r = e.s.call("POST", "/albums/"+albumID+"/photos", e.boss, fmt.Sprintf(`{"fileId":%q}`, up.FileID))
	return r.Code, r.Body.String(), up
}

func (e galleryEnv) auditCount(action string) int {
	e.t.Helper()
	var n int
	if err := e.s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND action = $2`, e.s.tenantID, action).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e galleryEnv) fileRow(fileID string) (key, contentType, status string, size int64) {
	e.t.Helper()
	if err := e.s.adm.QueryRow(bg, `SELECT object_key, content_type, status, size_bytes FROM files WHERE id = $1`, fileID).Scan(&key, &contentType, &status, &size); err != nil {
		e.t.Fatal(err)
	}
	return
}

// TestPhotosAreReEncodedCleanOnConfirm covers B1: what the client uploaded is never what is served. A JPEG with GPS
// and a comment comes out with none of it, upright, under a new object key with a thumbnail; the original is removed
// and the reusable signed link cannot swap the photo afterwards. A PNG loses its text chunk. A file that does not decode
// (a JPEG signature over garbage) and WebP are refused.
func TestPhotosAreReEncodedCleanOnConfirm(t *testing.T) {
	e := newGalleryEnv(t, true)
	s := e.s
	alb := e.album("Sports day", "institute", e.x.d(-30))

	raw := jpegWithMetadata(t, 40, 20)
	if !bytes.Contains(raw, []byte(secretMark)) || !bytes.Contains(raw, []byte("Exif")) {
		t.Fatal("the test file has no metadata to remove")
	}
	code, info, up := e.upload(alb, raw, "image/jpeg")
	if code != http.StatusCreated {
		t.Fatalf("confirm = %d %s", code, info)
	}
	newKey, ct, status, size := e.fileRow(up.FileID)
	origKey := strings.TrimPrefix(strings.SplitN(up.UploadURL, "?", 2)[0], "https://storage.test/")
	if newKey == origKey || status != "ready" || ct != "image/jpeg" {
		t.Errorf("file = key %q (uploaded as %q) %s %s; want a new key, ready, image/jpeg", newKey, origKey, status, ct)
	}
	if s.store.has(origKey) {
		t.Error("the uploaded original was not removed")
	}
	clean := s.store.get(newKey)
	for _, bad := range []string{secretMark, "Exif", "GPS"} {
		if strings.Contains(string(clean), bad) {
			t.Errorf("the clean copy still contains %q", bad)
		}
	}
	img, err := stdjpeg.Decode(bytes.NewReader(clean))
	if err != nil {
		t.Fatalf("clean copy does not decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 20 || b.Dy() != 40 {
		t.Errorf("clean copy is %dx%d, want 20x40: orientation 6 must be applied before the tag is dropped", b.Dx(), b.Dy())
	}
	if int64(len(clean)) != size || !strings.Contains(info, fmt.Sprintf(`"sizeBytes":%d`, len(clean))) {
		t.Errorf("recorded size %d, clean copy %d, response %s", size, len(clean), info)
	}
	thumb := s.store.get(newKey + ".thumb")
	if th, err := stdjpeg.Decode(bytes.NewReader(thumb)); err != nil || th.Bounds().Dx() == 0 {
		t.Errorf("thumbnail missing or does not decode: %v", err)
	}

	// the signed upload link is reusable until it expires: writing to it again changes nothing that is served
	s.store.put(t, up.UploadURL, []byte("<html>swapped</html>"))
	if !bytes.Equal(s.store.get(newKey), clean) {
		t.Error("the upload link could overwrite the served photo")
	}

	// a large photo gets a small thumbnail
	big := new(bytes.Buffer)
	if err := stdjpeg.Encode(big, testImage(1600, 1200), nil); err != nil {
		t.Fatal(err)
	}
	if code, info, up2 := e.upload(alb, big.Bytes(), "image/jpeg"); code != http.StatusCreated {
		t.Fatalf("big photo = %d %s", code, info)
	} else {
		k, _, _, _ := e.fileRow(up2.FileID)
		if th, err := stdjpeg.Decode(bytes.NewReader(s.store.get(k + ".thumb"))); err != nil || th.Bounds().Dx() != 480 || th.Bounds().Dy() != 360 {
			t.Errorf("thumbnail of a 1600x1200 photo = %v (%v), want 480x360", th.Bounds(), err)
		}
	}

	// a PNG loses its text chunk and stays a PNG
	code, info, up = e.upload(alb, pngWithText(t), "image/png")
	if code != http.StatusCreated {
		t.Fatalf("png = %d %s", code, info)
	}
	pk, pct, _, _ := e.fileRow(up.FileID)
	pb := s.store.get(pk)
	if pct != "image/png" || strings.Contains(string(pb), secretMark) || strings.Contains(string(pb), "tEXt") {
		t.Errorf("png copy: type %s, text chunk kept = %v", pct, strings.Contains(string(pb), "tEXt"))
	}
	if _, err := png.Decode(bytes.NewReader(pb)); err != nil {
		t.Errorf("png copy does not decode: %v", err)
	}

	// a JPEG signature over garbage does not decode: rejected, removed, no photo
	before := len(s.store.removed)
	code, info, up = e.upload(alb, jpeg, "image/jpeg")
	if code != http.StatusBadRequest || !strings.Contains(info, "bad_upload") {
		t.Errorf("undecodable jpeg = %d %s, want 400 bad_upload", code, info)
	}
	if _, _, st, _ := e.fileRow(up.FileID); st != "rejected" {
		t.Errorf("undecodable file status = %q, want rejected", st)
	}
	if len(s.store.removed) <= before {
		t.Error("the undecodable upload was not removed from storage")
	}
	var photos int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM album_photos WHERE album_id = $1`, alb).Scan(&photos); err != nil || photos != 3 {
		t.Errorf("photos in the album = %d (%v), want 3 (jpeg, big jpeg, png)", photos, err)
	}
	// a truncated but valid-looking JPEG is refused too
	if code, info, _ := e.upload(alb, raw[:len(raw)/3], "image/jpeg"); code != http.StatusBadRequest {
		t.Errorf("truncated jpeg = %d %s, want 400", code, info)
	}
	// WebP cannot be decoded here, so it is not accepted
	if r := s.call("POST", "/albums/"+alb+"/photos/upload", e.boss, `{"contentType":"image/webp","sizeBytes":1000}`); r.Code != http.StatusBadRequest {
		t.Errorf("webp upload = %d %s, want 400", r.Code, r.Body)
	}
}

// TestDeletingAnAlbumRemovesItsPhotos covers N1: the photos are retired, their files marked deleted and their objects
// and thumbnails removed from storage, in the album delete itself. It also covers the switch: turning photos off hides
// the gallery and stops uploads, but removing photos still works.
func TestDeletingAnAlbumRemovesItsPhotos(t *testing.T) {
	e := newGalleryEnv(t, true)
	s := e.s
	alb := e.album("Trip", "institute", e.x.d(-30))
	keep := e.album("Quiz", "institute", e.x.d(-20))
	var keys []string
	for i := 0; i < 2; i++ {
		code, info, up := e.upload(alb, photoJPEG, "image/jpeg")
		if code != http.StatusCreated {
			t.Fatalf("add = %d %s", code, info)
		}
		k, _, _, _ := e.fileRow(up.FileID)
		keys = append(keys, k, k+".thumb")
	}
	_, _, upKeep := e.upload(keep, photoJPEG, "image/jpeg")
	keepKey, _, _, _ := e.fileRow(upKeep.FileID)
	for _, k := range keys {
		if !s.store.has(k) {
			t.Fatalf("object %s missing before the delete", k)
		}
	}
	if r := s.call("DELETE", "/albums/"+alb, e.boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete album = %d %s", r.Code, r.Body)
	}
	for _, k := range keys {
		if s.store.has(k) {
			t.Errorf("object %s survived the album delete", k)
		}
	}
	var live, filesLeft int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE deleted_at IS NULL) FROM album_photos WHERE album_id = $1`, alb).Scan(&live); err != nil || live != 0 {
		t.Errorf("live photos of a deleted album = %d (%v)", live, err)
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM files f JOIN album_photos p ON p.file_id = f.id WHERE p.album_id = $1 AND f.status <> 'deleted'`, alb).Scan(&filesLeft); err != nil || filesLeft != 0 {
		t.Errorf("files of a deleted album not marked deleted = %d (%v)", filesLeft, err)
	}
	if n := e.auditCount("albums.photos_removed"); n != 1 {
		t.Errorf("photos_removed audit rows = %d, want 1", n)
	}
	if !s.store.has(keepKey) {
		t.Error("another album's photo was removed")
	}
	var keptLive int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM album_photos WHERE album_id = $1 AND deleted_at IS NULL`, keep).Scan(&keptLive); err != nil || keptLive != 1 {
		t.Errorf("other album's photos = %d (%v)", keptLive, err)
	}

	// the switch: off hides the gallery and stops uploads at once, removal still works, on brings it back
	var pid string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM album_photos WHERE album_id = $1`, keep).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if r := s.call("PUT", "/gallery-settings", e.boss, `{"photosEnabled":false}`); r.Code != http.StatusOK {
		t.Fatalf("turn off = %d", r.Code)
	}
	for _, path := range []string{"/gallery", "/gallery/" + keep, "/gallery/" + keep + "/photos/" + pid + "/link"} {
		if r := s.call("GET", path, e.boss, ""); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "gallery_disabled") {
			t.Errorf("GET %s while off = %d %s", path, r.Code, r.Body)
		}
	}
	if code, info, _ := e.upload(keep, photoJPEG, "image/jpeg"); code != http.StatusForbidden || !strings.Contains(info, "gallery_disabled") {
		t.Errorf("upload while off = %d %s", code, info)
	}
	if r := s.call("DELETE", "/albums/"+keep+"/photos/"+pid, e.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("remove a photo while off = %d, want 204", r.Code)
	}
	if n := e.auditCount("gallery_settings.photos_enabled"); n != 2 {
		t.Errorf("switch audit rows = %d, want 2 (on, off)", n)
	}
	// turning it on again with the same value writes no second row
	if r := s.call("PUT", "/gallery-settings", e.boss, `{"photosEnabled":false}`); r.Code != http.StatusOK {
		t.Fatal(r.Code)
	}
	if n := e.auditCount("gallery_settings.photos_enabled"); n != 2 {
		t.Errorf("an unchanged switch was audited again (%d)", n)
	}
}

// TestFamiliesSeeClassAlbumsOnlyForTheYearOfTheEvent covers B5 and N7: an album for a class is seen by families whose
// child was enrolled in that class in the academic year of the event, not by families who joined the class later, nor
// by those of a student promoted on; an event outside every academic year is staff only; a guardian link marked "no
// access" sees nothing.
func TestFamiliesSeeClassAlbumsOnlyForTheYearOfTheEvent(t *testing.T) {
	e := newGalleryEnv(t, true)
	s, x := e.s, e.x
	class6 := e.mk("/classes", `{"code":"VI","name":"Class 6","displayOrder":6}`)
	y0 := e.mk("/academic-years", fmt.Sprintf(`{"code":"Y0","name":"Last year","startDate":%q,"endDate":%q}`, x.d(-700), x.d(-400)))

	hash, _ := identity.HashPassword(password)
	kid := func(code string) string {
		return e.mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, code))
	}
	enrol := func(student, year, class, status string) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id, status) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6)`,
			s.tenantID, student, year, class, x.secA, status); err != nil {
			t.Fatal(err)
		}
	}
	parent := func(name, student string, noAccess bool) string {
		t.Helper()
		g := e.mk("/guardians", fmt.Sprintf(`{"name":%q,"phone":"9876543210"}`, name))
		link := e.mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, student, g))
		if noAccess {
			if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE id = $1`, link); err != nil {
				t.Fatal(err)
			}
		}
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id)
			VALUES ($1, $2::text, $2::text, 'active', $3, 'guardian', $4::uuid) RETURNING id::text`, s.tenantID, name, hash, g).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = 'parent'`, s.tenantID, uid); err != nil {
			t.Fatal(err)
		}
		return s.signIn(t, name).AccessToken
	}

	newKid := kid("NEW-1") // joined class 5 this year
	promoted := kid("PRO-1")
	stayer := kid("STAY-1") // last year's class 5 enrolment is still open
	enrol(newKid, x.year, x.class, "enrolled")
	enrol(promoted, y0, x.class, "completed")
	enrol(promoted, x.year, class6, "enrolled")
	enrol(stayer, y0, x.class, "enrolled")
	newFam, proFam, stayFam := parent("newfam", newKid, false), parent("profam", promoted, false), parent("stayfam", stayer, false)
	blocked := parent("blockedfam", newKid, true) // a guardian of the new child whose link is marked "no access"

	old5 := e.album("Class 5 last year", "classes", x.d(-500), x.class)
	cur5 := e.album("Class 5 this year", "classes", x.d(-30), x.class)
	cur6 := e.album("Class 6 this year", "classes", x.d(-30), class6)
	gap5 := e.album("Class 5 outside any year", "classes", x.d(300), x.class)
	all := e.album("Whole school", "institute", x.d(-30))
	for _, a := range []string{old5, cur5, cur6, gap5, all} {
		if code, info, _ := e.upload(a, photoJPEG, "image/jpeg"); code != http.StatusCreated {
			t.Fatalf("photo = %d %s", code, info)
		}
	}

	sees := func(who, tok string, want ...string) {
		t.Helper()
		r := s.call("GET", "/gallery", tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("%s grid = %d %s", who, r.Code, r.Body)
		}
		got := map[string]bool{}
		for _, a := range decode[galleryPage](t, r).Items {
			got[a.ID] = true
		}
		if len(got) != len(want) {
			t.Errorf("%s sees %d albums, want %d", who, len(got), len(want))
		}
		for _, id := range want {
			if !got[id] {
				t.Errorf("%s does not see album %s", who, id)
			}
		}
	}
	sees("staff", e.boss, old5, cur5, cur6, gap5, all)
	sees("a family that joined class 5 this year", newFam, cur5, all)
	sees("the family of a student promoted to class 6", proFam, cur6, all)
	sees("a family whose child is still enrolled in last year's class 5", stayFam, old5, all)
	sees("a guardian whose link is marked no access (only the whole-school album)", blocked, all)

	// opening and the links follow the same rule
	var pid string
	if err := s.adm.QueryRow(bg, `SELECT p.id::text FROM album_photos p WHERE p.album_id = $1`, old5).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/gallery/"+old5, newFam, ""); r.Code != http.StatusNotFound {
		t.Errorf("new family opens last year's album = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/gallery/"+old5+"/photos/"+pid+"/link", newFam, ""); r.Code != http.StatusNotFound {
		t.Errorf("new family takes a link to last year's photo = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/gallery/"+cur5, blocked, ""); r.Code != http.StatusNotFound {
		t.Errorf("a no-access guardian opens the class album = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/gallery/"+old5, stayFam, ""); r.Code != http.StatusOK {
		t.Errorf("the family of the student enrolled that year opens it = %d, want 200", r.Code)
	}
}
