package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type galleryPhoto struct {
	ID, AlbumID, ContentType string
	Caption                  *string
}

type galleryAlbum struct {
	ID, Title, State string
	PhotoCount       int
	CoverPhotoID     *string
	Photos           []galleryPhoto
}

type galleryPage struct{ Items []galleryAlbum }

type photoLinkBody struct{ URL, ContentType string }

// TestGalleryShowsEachViewerTheirAlbumsAndPhotos covers COM-01: what a manager, a teacher, a parent, a student and an
// unlinked account see in the grid, the album and the photo links (404 for everything outside the audience), the
// audit trail of links and openings, the upload rules (type, size, real bytes, owner, replay, 200-photo cap), removal,
// and the disabled module.
func TestGalleryShowsEachViewerTheirAlbumsAndPhotos(t *testing.T) {
	s := newAccessStack(t)
	boss, clerk, acct, nobody, tina := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken, s.signIn(t, "tina").AccessToken
	x := newDiarySetup(t, s, boss)
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	class6 := mk("/classes", `{"code":"VI","name":"Class 6","displayOrder":6}`)
	sec6 := mk("/sections", `{"code":"C","name":"C"}`)
	mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, x.year, class6, sec6))
	enrol := func(code, name, class, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, x.year, class, sec))
		return kid
	}
	asha, ravi := enrol("R-1", "Asha", x.class, x.secA), enrol("R-2", "Ravi", class6, sec6)
	hash, _ := identity.HashPassword(password)
	account := func(name, personType, personID, role string) string {
		t.Helper()
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id)
			VALUES ($1, $2::text, $2::text, 'active', $3, NULLIF($4, ''), NULLIF($5, '')::uuid) RETURNING id::text`, s.tenantID, name, hash, personType, personID).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
			t.Fatal(err)
		}
		return s.signIn(t, name).AccessToken
	}
	parentOf := func(name, kid string) string {
		g := mk("/guardians", fmt.Sprintf(`{"name":%q,"phone":"9876543210"}`, name))
		mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, kid, g))
		return account(name, "guardian", g, "parent")
	}
	mum, dad := parentOf("ashamum", asha), parentOf("raviDad", ravi)
	student := account("asha", "student", asha, "student")
	stray := account("stray", "", "", "parent") // a parent role with no person link
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}

	album := func(tok, title, audience, state string, classIDs ...string) string {
		t.Helper()
		r := s.call("POST", "/albums", tok, albumJSONOn(x.d(-30), title, audience, state, classIDs...))
		if r.Code != http.StatusCreated {
			t.Fatalf("album %s = %d %s", title, r.Code, r.Body)
		}
		return decode[albumBody](t, r).ID
	}
	// upload plays the whole flow: signed link, the client's PUT, confirm.
	upload := func(tok, albumID string, body []byte, contentType string, caption string) (int, galleryPhoto, string) {
		t.Helper()
		r := s.call("POST", "/albums/"+albumID+"/photos/upload", tok, fmt.Sprintf(`{"contentType":%q,"sizeBytes":%d}`, contentType, len(body)))
		if r.Code != http.StatusCreated {
			return r.Code, galleryPhoto{}, r.Body.String()
		}
		up := decode[uploadOut](t, r)
		s.store.put(t, up.UploadURL, body)
		cap := "null"
		if caption != "" {
			cap = fmt.Sprintf("%q", caption)
		}
		r = s.call("POST", "/albums/"+albumID+"/photos", tok, fmt.Sprintf(`{"fileId":%q,"caption":%s}`, up.FileID, cap))
		if r.Code != http.StatusCreated {
			return r.Code, galleryPhoto{}, r.Body.String()
		}
		return r.Code, decode[galleryPhoto](t, r), up.FileID
	}
	add := func(tok, albumID, caption string) galleryPhoto {
		t.Helper()
		code, p, info := upload(tok, albumID, photoJPEG, "image/jpeg", caption)
		if code != http.StatusCreated {
			t.Fatalf("add photo = %d %s", code, info)
		}
		return p
	}

	// photos are off until the school turns them on (A-66): nothing is served or uploaded, for any role, and the
	// switch is itself protected by the institute-settings permission
	bootstrap := decode[albumBody](t, s.call("POST", "/albums", boss, albumJSONOn(x.d(-30), "Bootstrap", "institute", "published"))).ID
	if r := s.call("GET", "/gallery-settings", boss, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"photosEnabled":false`) {
		t.Errorf("default switch = %d %s, want off", r.Code, r.Body)
	}
	for name, tok := range map[string]string{"admin": boss, "parent": mum} {
		if r := s.call("GET", "/gallery", tok, ""); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "gallery_disabled") {
			t.Errorf("%s opens the gallery while off = %d %s, want 403 gallery_disabled", name, r.Code, r.Body)
		}
	}
	if r := s.call("POST", "/albums/"+bootstrap+"/photos/upload", boss, `{"contentType":"image/jpeg","sizeBytes":100}`); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "gallery_disabled") {
		t.Errorf("upload while off = %d %s, want 403 gallery_disabled", r.Code, r.Body)
	}
	for name, tok := range map[string]string{"accountant": acct, "parent": mum, "teacher": tina} {
		if r := s.call("PUT", "/gallery-settings", tok, `{"photosEnabled":true}`); r.Code != http.StatusForbidden {
			t.Errorf("%s turns photos on = %d, want 403", name, r.Code)
		}
	}
	if r := s.call("PUT", "/gallery-settings", boss, `{"photosEnabled":true}`); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"photosEnabled":true`) {
		t.Fatalf("turn on = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/albums/"+bootstrap, boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("remove bootstrap album = %d", r.Code)
	}

	inst := album(boss, "Annual day", "institute", "published")
	c5 := album(clerk, "Class 5 trip", "classes", "published", x.class)
	c6 := album(boss, "Class 6 quiz", "classes", "published", class6)
	staff := album(boss, "Staff picnic", "staff", "published")
	draft5 := album(boss, "Class 5 art", "classes", "draft", x.class)
	pInst, pC5a, pC5b := add(boss, inst, "Stage"), add(boss, c5, "Bus"), add(clerk, c5, "")
	pC6, pStaff, pDraft := add(boss, c6, ""), add(boss, staff, ""), add(boss, draft5, "Easel")
	if pInst.ContentType != "image/jpeg" || pC5a.Caption == nil || *pC5a.Caption != "Bus" || pC5b.Caption != nil {
		t.Errorf("photos = %+v %+v %+v", pInst, pC5a, pC5b)
	}

	grid := func(tok string) map[string]galleryAlbum {
		t.Helper()
		r := s.call("GET", "/gallery", tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("grid = %d %s", r.Code, r.Body)
		}
		out := map[string]galleryAlbum{}
		for _, a := range decode[galleryPage](t, r).Items {
			out[a.ID] = a
		}
		return out
	}
	same := func(who string, got map[string]galleryAlbum, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s sees %d albums, want %d: %+v", who, len(got), len(want), got)
		}
		for _, id := range want {
			if _, ok := got[id]; !ok {
				t.Errorf("%s does not see album %s", who, id)
			}
		}
	}

	// a teacher who also holds a grant this resource cannot apply (an "owned" scope) is refused rather than guessed at
	var rid, mixedID string
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'ownedviewer', 'ownedviewer') RETURNING id::text`, s.tenantID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, 'com.gallery.view', 'owned')`, s.tenantID, rid); err != nil {
		t.Fatal(err)
	}
	mixed := account("mixed", "", "", "teacher")
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'mixed'`, s.tenantID).Scan(&mixedID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, mixedID, rid); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, mixedID, x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}

	// the matrix: who sees which published album (a draft is never in the grid)
	if r := s.call("GET", "/gallery", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		if r := s.call("GET", "/gallery", tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", name, r.Code)
		}
	}
	bossGrid := grid(boss)
	same("admin", bossGrid, inst, c5, c6, staff)
	same("registrar", grid(clerk), inst, c5, c6, staff)
	same("teacher of class 5", grid(tina), inst, c5, staff)
	same("mother of a class 5 child", grid(mum), inst, c5)
	same("father of a class 6 child", grid(dad), inst, c6)
	same("class 5 student", grid(student), inst, c5)
	same("parent role without a person link", grid(stray))
	same("teacher with a grant the gallery cannot apply", grid(mixed))
	if a := bossGrid[c5]; a.PhotoCount != 2 || a.CoverPhotoID == nil || *a.CoverPhotoID != pC5a.ID || a.State != "published" {
		t.Errorf("grid album = %+v, want 2 photos and the first as cover", a)
	}
	if r := s.call("GET", "/gallery?q=quiz", mum, ""); len(decode[galleryPage](t, r).Items) != 0 {
		t.Errorf("search must stay inside the audience: %s", r.Body)
	}
	if r := s.call("GET", "/gallery?q=quiz&category=", boss, ""); len(decode[galleryPage](t, r).Items) != 1 {
		t.Errorf("search = %s", r.Body)
	}

	// opening an album and getting a photo link follow the same audience; outside it everything is 404
	open := func(tok, id string) (int, galleryAlbum) {
		r := s.call("GET", "/gallery/"+id, tok, "")
		if r.Code != http.StatusOK {
			return r.Code, galleryAlbum{}
		}
		return r.Code, decode[galleryAlbum](t, r)
	}
	if code, a := open(mum, c5); code != http.StatusOK || len(a.Photos) != 2 || a.PhotoCount != 2 {
		t.Errorf("mother opens class 5 album = %d %+v", code, a)
	}
	for name, c := range map[string]struct{ tok, id string }{
		"mother, class 6 album": {mum, c6}, "mother, staff album": {mum, staff}, "mother, draft": {mum, draft5}, "student, class 6": {student, c6},
		"father, class 5": {dad, c5}, "teacher, other class": {tina, c6}, "teacher, someone else's draft": {tina, draft5}, "stray, school-wide": {stray, inst},
		"unknown id": {boss, "00000000-0000-4000-8000-000000000000"},
	} {
		if code, _ := open(c.tok, c.id); code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, code)
		}
	}
	if code, a := open(boss, draft5); code != http.StatusOK || a.State != "draft" || len(a.Photos) != 1 {
		t.Errorf("admin opens a draft = %d %+v", code, a)
	}
	link := func(tok, albumID, photoID string) (int, photoLinkBody) {
		r := s.call("GET", "/gallery/"+albumID+"/photos/"+photoID+"/link", tok, "")
		if r.Code != http.StatusOK {
			return r.Code, photoLinkBody{}
		}
		return r.Code, decode[photoLinkBody](t, r)
	}
	code, l := link(mum, c5, pC5a.ID)
	if code != http.StatusOK || !strings.Contains(l.URL, "t/"+s.tenantID+"/album_photo/"+c5+"/") || !strings.Contains(l.URL, "ttl=5m0s") || !strings.Contains(l.URL, "ct=image%2Fjpeg") {
		t.Errorf("link = %d %+v", code, l)
	}
	// links may not be cached and are shown inline (signed into the link)
	if !strings.Contains(l.URL, "cc=private%2C+no-store") && !strings.Contains(l.URL, "cc=private%2C%20no-store") || !strings.Contains(l.URL, "cd=inline") {
		t.Errorf("link must pin private, no-store and inline: %s", l.URL)
	}
	for name, c := range map[string]struct{ tok, album, photo string }{
		"mother, another class's photo": {mum, c6, pC6.ID}, "mother, photo of another album via her album": {mum, c5, pC6.ID},
		"mother, staff photo": {mum, staff, pStaff.ID}, "mother, draft photo": {mum, draft5, pDraft.ID}, "student, class 6 photo": {student, c6, pC6.ID},
		"stray": {stray, inst, pInst.ID}, "teacher, other class": {tina, c6, pC6.ID},
	} {
		if code, _ := link(c.tok, c.album, c.photo); code != http.StatusNotFound {
			t.Errorf("link %s = %d, want 404", name, code)
		}
	}
	if code, _ := link(tina, staff, pStaff.ID); code != http.StatusOK {
		t.Errorf("teacher link to a staff album = %d", code)
	}
	// more links from the same album in the window (another photo, the thumbnail) are not audited again
	if code, _ := link(mum, c5, pC5b.ID); code != http.StatusOK {
		t.Errorf("mother's second link = %d", code)
	}
	if r := s.call("GET", "/gallery/"+c5+"/photos/"+pC5a.ID+"/link?variant=thumbnail", mum, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), ".thumb") || !strings.Contains(r.Body.String(), `"contentType":"image/jpeg"`) {
		t.Errorf("thumbnail link = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/gallery/"+c5+"/photos/"+pC6.ID+"/link?variant=thumbnail", mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("thumbnail of another class's photo = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/gallery/"+c5+"/photos/"+pC5a.ID+"/link?variant=huge", mum, ""); r.Code != http.StatusBadRequest {
		t.Errorf("unknown variant = %d, want 400", r.Code)
	}

	// every album opened is audited with its photo count, and a person's links from one album in a window once; never the search text
	var opened, links, listed int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action = 'gallery.view'), count(*) FILTER (WHERE action = 'gallery.photo_link'),
		count(*) FILTER (WHERE action = 'gallery.list') FROM audit_log WHERE tenant_id = $1`, s.tenantID).Scan(&opened, &links, &listed); err != nil {
		t.Fatal(err)
	}
	if opened != 2 || links != 2 || listed < 9 {
		t.Errorf("audit: opened=%d links=%d lists=%d, want 2, 2 and at least 9", opened, links, listed)
	}
	var shown int
	if err := s.adm.QueryRow(bg, `SELECT (after->>'photos')::int FROM audit_log WHERE tenant_id = $1 AND action = 'gallery.view' AND resource_id = $2 ORDER BY id LIMIT 1`, s.tenantID, c5).Scan(&shown); err != nil || shown != 2 {
		t.Errorf("album opening audited %d photos (%v), want 2", shown, err)
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND action = 'gallery.list' AND after::text ILIKE '%quiz%'`, s.tenantID).Scan(&listed); err != nil || listed != 0 {
		t.Errorf("search text reached the audit trail (%d, %v)", listed, err)
	}

	// who may add photos: the permission, then the album (a teacher only their own)
	for name, tok := range map[string]string{"mother": mum, "student": student, "accountant": acct} {
		if code, _, info := upload(tok, c5, photoJPEG, "image/jpeg", ""); code != http.StatusForbidden && code != http.StatusNotFound {
			t.Errorf("%s uploads = %d %s, want refused", name, code, info)
		}
	}
	if code, _, _ := upload(mum, c5, photoJPEG, "image/jpeg", ""); code != http.StatusForbidden {
		t.Errorf("mother uploads = %d, want 403", code)
	}
	if code, _, _ := upload(tina, c5, photoJPEG, "image/jpeg", ""); code != http.StatusNotFound {
		t.Errorf("teacher adds to another's album = %d, want 404", code)
	}
	mine := decode[albumBody](t, s.call("POST", "/albums", tina, albumJSONOn(x.d(-30), "Craft day", "classes", "published", x.class))).ID
	if code, _, info := upload(tina, mine, photoJPEG, "image/jpeg", "Paper boats"); code != http.StatusCreated {
		t.Errorf("teacher adds to own album = %d %s", code, info)
	}
	if r := s.call("DELETE", "/albums/"+c5+"/photos/"+pC5a.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher removes from another's album = %d, want 404", r.Code)
	}

	// upload rules: type, size, the real bytes, the starter, a replay
	if r := s.call("POST", "/albums/"+c5+"/photos/upload", boss, `{"contentType":"image/gif","sizeBytes":100}`); r.Code != http.StatusBadRequest {
		t.Errorf("gif = %d, want 400", r.Code)
	}
	if r := s.call("POST", "/albums/"+c5+"/photos/upload", boss, `{"contentType":"image/jpeg","sizeBytes":10485761}`); r.Code != http.StatusBadRequest {
		t.Errorf("11 MB = %d, want 400", r.Code)
	}
	if code, _, info := upload(boss, c5, []byte("<html><script>alert(1)</script></html>"+strings.Repeat(" ", 600)), "image/jpeg", ""); code != http.StatusBadRequest || !strings.Contains(info, "bad_upload") {
		t.Errorf("html posing as jpeg = %d %s, want 400 bad_upload", code, info)
	}
	if len(s.store.removed) == 0 {
		t.Error("a rejected upload must be removed from storage")
	}
	r := s.call("POST", "/albums/"+c5+"/photos/upload", boss, fmt.Sprintf(`{"contentType":"image/jpeg","sizeBytes":%d}`, len(photoJPEG)))
	up := decode[uploadOut](t, r)
	s.store.put(t, up.UploadURL, photoJPEG)
	if r := s.call("POST", "/albums/"+c5+"/photos", clerk, fmt.Sprintf(`{"fileId":%q}`, up.FileID)); r.Code != http.StatusNotFound {
		t.Errorf("confirmed by someone else = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/albums/"+c6+"/photos", boss, fmt.Sprintf(`{"fileId":%q}`, up.FileID)); r.Code != http.StatusNotFound {
		t.Errorf("confirmed for another album = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/albums/"+c5+"/photos", boss, fmt.Sprintf(`{"fileId":%q,"caption":%q}`, up.FileID, strings.Repeat("x", 201))); r.Code != http.StatusBadRequest {
		t.Errorf("long caption = %d, want 400", r.Code)
	}
	if r := s.call("POST", "/albums/"+c5+"/photos", boss, fmt.Sprintf(`{"fileId":%q}`, up.FileID)); r.Code != http.StatusCreated {
		t.Errorf("confirm = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/albums/"+c5+"/photos", boss, fmt.Sprintf(`{"fileId":%q}`, up.FileID)); r.Code != http.StatusNotFound {
		t.Errorf("replay = %d, want 404", r.Code)
	}

	// an album holds at most 200 photos
	if _, err := s.adm.Exec(bg, `WITH f AS (
			INSERT INTO files (tenant_id, purpose, subject_id, object_key, content_type, size_bytes, status)
			SELECT $1, 'album_photo', $2::uuid, 'bulk/' || g, 'image/jpeg', 1000, 'ready' FROM generate_series(1, 196) g RETURNING id)
		INSERT INTO album_photos (tenant_id, album_id, file_id) SELECT $1, $2::uuid, id FROM f`, s.tenantID, c5); err != nil {
		t.Fatal(err)
	}
	if code, _, info := upload(boss, c5, photoJPEG, "image/jpeg", ""); code != http.StatusCreated {
		t.Errorf("the 200th photo = %d %s", code, info)
	}
	if code, _, info := upload(boss, c5, photoJPEG, "image/jpeg", ""); code != http.StatusConflict || !strings.Contains(info, "album_full") {
		t.Errorf("the 201st photo = %d %s, want 409 album_full", code, info)
	}

	// removing a photo retires the row and the file
	if r := s.call("DELETE", "/albums/"+inst+"/photos/"+pInst.ID, boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if code, _ := link(boss, inst, pInst.ID); code != http.StatusNotFound {
		t.Errorf("link to a removed photo = %d, want 404", code)
	}
	if r := s.call("DELETE", "/albums/"+inst+"/photos/"+pInst.ID, boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", r.Code)
	}
	var status string
	if err := s.adm.QueryRow(bg, `SELECT f.status FROM files f JOIN album_photos p ON p.file_id = f.id WHERE p.id = $1`, pInst.ID).Scan(&status); err != nil || status != "deleted" {
		t.Errorf("removed photo file = %q (%v)", status, err)
	}
	if r := s.call("GET", "/albums/"+inst, boss, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"photoCount":0`) {
		t.Errorf("album photoCount after removal = %s", r.Body)
	}

	// a school without the Communication module has no gallery
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'com'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/gallery", mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("module off = %d, want 404", r.Code)
	}
}
