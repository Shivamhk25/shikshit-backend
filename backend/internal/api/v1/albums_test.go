package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type albumBody struct {
	ID, Code, Title, Audience, State, EventDate string
	LiveOn                                      *string
	ClassIds, ClassNames, Tags                  []string
}

type albumPage struct{ Items []albumBody }

func albumJSON(title, audience, state string, classIDs ...string) string {
	return albumJSONOn("2026-11-14", title, audience, state, classIDs...)
}

// albumJSONOn is albumJSON for an event on the given date.
func albumJSONOn(date, title, audience, state string, classIDs ...string) string {
	ids := `[]`
	if len(classIDs) > 0 {
		ids = `["` + strings.Join(classIDs, `","`) + `"]`
	}
	return fmt.Sprintf(`{"title":%q,"eventDate":%q,"audience":%q,"state":%q,"classIds":%s}`, title, date, audience, state, ids)
}

// TestAlbumsFollowPermissionsAudienceAndTeacherScope covers the COM-02 rules: the permission matrix (no role, an
// accountant, a view-only role, a parent and a student), the audience rules, publishing, a teacher's limits to their own
// classes and their own albums, the disabled module, and the audit trail.
func TestAlbumsFollowPermissionsAudienceAndTeacherScope(t *testing.T) {
	s := newAccessStack(t)
	boss, clerk, pria := s.signIn(t, "boss").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "pria").AccessToken
	acct, nobody, tina := s.signIn(t, "acct").AccessToken, s.signIn(t, "nobody").AccessToken, s.signIn(t, "tina").AccessToken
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
	mapC := mk("/class-section-mappings", fmt.Sprintf(`{"yearId":%q,"classId":%q,"sectionId":%q}`, x.year, class6, x.secA))
	_ = mapC

	// a role that may only view albums, school-wide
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
	var rid string
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'albumviewer', 'albumviewer') RETURNING id::text`, s.tenantID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2, 'com.albums.view', 'tenant')`, s.tenantID, rid); err != nil {
		t.Fatal(err)
	}
	viewer := account("albumviewer", "", "", "albumviewer")

	create := func(tok, body string, want int) albumBody {
		t.Helper()
		r := s.call("POST", "/albums", tok, body)
		if r.Code != want {
			t.Fatalf("create %s = %d %s, want %d", body, r.Code, r.Body, want)
		}
		if want != http.StatusCreated {
			return albumBody{}
		}
		return decode[albumBody](t, r)
	}
	list := func(tok, query string) []albumBody {
		t.Helper()
		r := s.call("GET", "/albums"+query, tok, "")
		if r.Code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, r.Code, r.Body)
		}
		return decode[albumPage](t, r).Items
	}
	has := func(items []albumBody, ids ...string) bool {
		if len(items) != len(ids) {
			return false
		}
		for _, id := range ids {
			found := false
			for _, it := range items {
				found = found || it.ID == id
			}
			if !found {
				return false
			}
		}
		return true
	}

	// permission matrix on the contract
	if r := s.call("GET", "/albums", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, tok := range map[string]string{"accountant": acct, "nobody": nobody} {
		if r := s.call("GET", "/albums", tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s list = %d, want 403", name, r.Code)
		}
		create(tok, albumJSON("X", "staff", "draft"), http.StatusForbidden)
	}
	create(viewer, albumJSON("X", "staff", "draft"), http.StatusForbidden)

	// the admin, principal and registrar manage albums; the code is given by the database
	draftStaff := create(boss, albumJSON("Staff picnic", "staff", "draft"), http.StatusCreated)
	instPub := create(pria, albumJSON("Annual day", "institute", "published"), http.StatusCreated)
	c5Pub := create(clerk, albumJSON("Class 5 trip", "classes", "published", x.class), http.StatusCreated)
	c6Pub := create(boss, albumJSON("Class 6 quiz", "classes", "published", class6), http.StatusCreated)
	c5Draft := create(boss, albumJSON("Class 5 art", "classes", "draft", x.class), http.StatusCreated)
	if draftStaff.Code != "ALB-000001" || c5Draft.Code != "ALB-000005" {
		t.Errorf("codes = %s, %s", draftStaff.Code, c5Draft.Code)
	}
	if draftStaff.LiveOn != nil || instPub.LiveOn == nil || len(c5Pub.ClassNames) != 1 || c5Pub.ClassNames[0] != "Class 5" || c5Pub.ClassIds[0] != x.class {
		t.Errorf("state fields = %+v %+v %+v", draftStaff, instPub, c5Pub)
	}
	all := []string{draftStaff.ID, instPub.ID, c5Pub.ID, c6Pub.ID, c5Draft.ID}
	if !has(list(viewer, ""), all...) {
		t.Errorf("view-only list = %+v, want all five", list(viewer, ""))
	}

	// field rules
	for name, body := range map[string]string{
		"required":       albumJSON("A", "classes", "draft"),
		"not_allowed":    albumJSON("A", "staff", "draft", x.class),
		"not_found":      albumJSON("A", "classes", "draft", "00000000-0000-4000-8000-000000000000"),
		"before_start":   `{"title":"A","eventDate":"2026-11-14","endsOn":"2026-11-13","audience":"staff","state":"draft"}`,
		"invalid_choice": `{"title":"A","eventDate":"2026-11-14","audience":"world","state":"draft"}`,
	} {
		if r := s.call("POST", "/albums", boss, body); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), name) {
			t.Errorf("%s = %d %s, want 400", name, r.Code, r.Body)
		}
	}

	// publishing stamps liveOn once; back to draft clears it
	put := func(tok, id, body string, want int) albumBody {
		t.Helper()
		r := s.call("PUT", "/albums/"+id, tok, body)
		if r.Code != want {
			t.Fatalf("PUT %s = %d %s, want %d", id, r.Code, r.Body, want)
		}
		if want != http.StatusOK {
			return albumBody{}
		}
		return decode[albumBody](t, r)
	}
	pub := put(boss, c5Draft.ID, albumJSON("Class 5 art", "classes", "published", x.class), http.StatusOK)
	if pub.LiveOn == nil {
		t.Errorf("published album has no liveOn")
	}
	if again := put(boss, c5Draft.ID, albumJSON("Class 5 art 2", "classes", "published", x.class), http.StatusOK); again.LiveOn == nil || *again.LiveOn != *pub.LiveOn {
		t.Errorf("liveOn changed on edit: %v vs %v", again.LiveOn, pub.LiveOn)
	}
	if back := put(boss, c5Draft.ID, albumJSON("Class 5 art 2", "classes", "draft", x.class), http.StatusOK); back.LiveOn != nil {
		t.Errorf("draft keeps liveOn %v", back.LiveOn)
	}

	// filters
	if got := list(boss, "?audience=classes"); len(got) != 3 {
		t.Errorf("audience filter = %d, want 3", len(got))
	}
	if got := list(boss, "?classId="+class6); !has(got, c6Pub.ID) {
		t.Errorf("classId filter = %+v", got)
	}
	if got := list(boss, "?state=draft&q=picnic"); !has(got, draftStaff.ID) {
		t.Errorf("state+search = %+v", got)
	}

	// a teacher with no class section assigned sees nothing, like every class-section limit
	if got := list(tina, ""); len(got) != 0 {
		t.Errorf("unassigned teacher list = %+v, want none", got)
	}
	create(tina, albumJSON("T", "classes", "draft", x.class), http.StatusBadRequest)
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	if got := list(tina, ""); !has(got, instPub.ID, c5Pub.ID) {
		t.Errorf("assigned teacher list = %+v, want the school-wide album and Class 5's published one", got)
	}
	for name, id := range map[string]string{"draft for staff": draftStaff.ID, "another class": c6Pub.ID, "draft of own class by someone else": c5Draft.ID} {
		if r := s.call("GET", "/albums/"+id, tina, ""); r.Code != http.StatusNotFound {
			t.Errorf("teacher GET %s = %d, want 404", name, r.Code)
		}
	}
	if r := s.call("GET", "/albums/"+c5Pub.ID, tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher GET own class album = %d", r.Code)
	}
	// a teacher shares only with their own classes, and changes only their own albums
	create(tina, albumJSON("T", "staff", "draft"), http.StatusBadRequest)
	create(tina, albumJSON("T", "institute", "published"), http.StatusBadRequest)
	if r := s.call("POST", "/albums", tina, albumJSON("T", "classes", "draft", class6)); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "classIds") {
		t.Errorf("teacher other class = %d %s", r.Code, r.Body)
	}
	mine := create(tina, albumJSON("Our craft day", "classes", "draft", x.class), http.StatusCreated)
	if got := list(tina, "?state=draft"); !has(got, mine.ID) {
		t.Errorf("teacher's own draft list = %+v", got)
	}
	if r := s.call("GET", "/albums/"+mine.ID, clerk, ""); r.Code != http.StatusOK {
		t.Errorf("registrar reads the teacher's draft = %d", r.Code)
	}
	put(tina, mine.ID, albumJSON("Our craft day", "classes", "published", x.class), http.StatusOK)
	put(tina, c5Pub.ID, albumJSON("Hijack", "classes", "published", x.class), http.StatusNotFound)
	put(tina, mine.ID, albumJSON("Our craft day", "classes", "published", class6), http.StatusBadRequest)
	put(tina, mine.ID, albumJSON("Our craft day", "institute", "published"), http.StatusBadRequest)
	if r := s.call("DELETE", "/albums/"+c5Pub.ID, tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher deletes another's album = %d, want 404", r.Code)
	}
	if r := s.call("DELETE", "/albums/"+mine.ID, tina, ""); r.Code != http.StatusNoContent {
		t.Errorf("teacher deletes own album = %d", r.Code)
	}
	if r := s.call("DELETE", "/albums/"+c6Pub.ID, clerk, ""); r.Code != http.StatusNoContent {
		t.Errorf("registrar deletes = %d", r.Code)
	}
	if r := s.call("GET", "/albums/"+c6Pub.ID, boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted album GET = %d, want 404", r.Code)
	}

	// a linked parent sees nothing here and a student is refused (families use the gallery); neither can write
	kid := mk("/students", `{"registrationCode":"R-1","firstName":"Asha","gender":"female","dateOfBirth":"2015-06-01"}`)
	mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, x.year, x.class, x.secA))
	g := mk("/guardians", `{"name":"Mum","phone":"9876543210"}`)
	mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, kid, g))
	parent := account("mum", "guardian", g, "parent")
	student := account("asha", "student", kid, "student")
	if got := list(parent, ""); len(got) != 0 {
		t.Errorf("parent list = %+v, want none (staff-only and school-wide albums included)", got)
	}
	for _, id := range []string{instPub.ID, draftStaff.ID} {
		if r := s.call("GET", "/albums/"+id, parent, ""); r.Code != http.StatusNotFound {
			t.Errorf("parent GET = %d, want 404", r.Code)
		}
	}
	if r := s.call("GET", "/albums", student, ""); r.Code != http.StatusForbidden {
		t.Errorf("student list = %d %s, want 403", r.Code, r.Body)
	}
	for name, tok := range map[string]string{"parent": parent, "student": student} {
		create(tok, albumJSON("X", "institute", "published"), http.StatusForbidden)
		_ = name
	}

	// every write and every read is in the audit trail, without the search text
	var writes, reads int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE action IN ('albums.create','albums.update','albums.delete')),
		count(*) FILTER (WHERE action IN ('albums.list','albums.view')) FROM audit_log WHERE tenant_id = $1 AND resource_type = 'album'`, s.tenantID).Scan(&writes, &reads); err != nil {
		t.Fatal(err)
	}
	if writes < 10 || reads < 10 {
		t.Errorf("audit rows: writes=%d reads=%d", writes, reads)
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND resource_type = 'album' AND after::text ILIKE '%picnic%' AND action = 'albums.list'`, s.tenantID).Scan(&reads); err != nil || reads != 0 {
		t.Errorf("search text reached the audit trail (%d, %v)", reads, err)
	}

	// a school without the Communication module has no albums at all
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'com'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/albums", boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("module off = %d, want 404", r.Code)
	}
}

// TestAlbumClassLinksStayInsideTheInstitute: the composite tenant keys refuse an album that points at another
// institute's class, and the code counter is per institute.
func TestAlbumClassLinksStayInsideTheInstitute(t *testing.T) {
	s := newAccessStack(t)
	var other, otherClass, album string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('other', 'Other') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO classes (tenant_id, code, name, display_order) VALUES ($1, 'X', 'Class X', 1) RETURNING id::text`, other).Scan(&otherClass); err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{s.tenantID, other} {
		var code string
		if err := s.adm.QueryRow(bg, `INSERT INTO albums (tenant_id, title, event_date) VALUES ($1, 'A', '2026-11-14') RETURNING id::text || ' ' || code`, tenant).Scan(&code); err != nil {
			t.Fatal(err)
		}
		if tenant == s.tenantID {
			album = strings.Fields(code)[0]
		}
		if !strings.HasSuffix(code, "ALB-000001") {
			t.Errorf("each institute counts from 1: %s", code)
		}
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO album_classes (tenant_id, album_id, class_id) VALUES ($1, $2, $3)`, s.tenantID, album, otherClass); err == nil {
		t.Error("an album linked another institute's class")
	}
}
