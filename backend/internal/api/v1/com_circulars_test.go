package apiv1_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/circulars"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

type circularItem struct {
	ID, Title, Body, Importance, AudienceKind, Status string
	Channels, AudienceIds                             []string
	ReachedCount                                      int
	SendAt, SentAt                                    *string
}

type circularPage struct{ Items []circularItem }

// circularWorld is a school with two sections of Class 5 (A: Asha, B: Meera), a parent for each child, a parent whose
// link is marked "no access", Meera's own student account, and a few staff.
type circularWorld struct {
	s                        accessStack
	x                        diarySetup
	boss, tina, clerk, acct  string // tokens
	mum, dad, ashaSelf       string // tokens
	mumID, dadID, ashaSelfID string
	ashaDadID                string // the Asha parent whose link is "no access"
}

func newCircularWorld(t *testing.T) circularWorld {
	t.Helper()
	s := newAccessStack(t)
	w := circularWorld{s: s}
	w.boss, w.tina, w.clerk, w.acct = s.signIn(t, "boss").AccessToken, s.signIn(t, "tina").AccessToken, s.signIn(t, "clerk").AccessToken, s.signIn(t, "acct").AccessToken
	w.x = newDiarySetup(t, s, w.boss)
	mk := func(path, b string) string {
		t.Helper()
		rec := s.call("POST", path, w.boss, b)
		if rec.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, rec.Code, rec.Body)
		}
		return decode[idBody](t, rec).ID
	}
	enrol := func(code, name, sec string) string {
		kid := mk("/students", fmt.Sprintf(`{"registrationCode":%q,"firstName":%q,"gender":"female","dateOfBirth":"2015-06-01"}`, code, name))
		mk("/student-enrollments", fmt.Sprintf(`{"studentId":%q,"yearId":%q,"classId":%q,"sectionId":%q}`, kid, w.x.year, w.x.class, sec))
		return kid
	}
	asha, meera := enrol("R-1", "Asha", w.x.secA), enrol("R-2", "Meera", w.x.secB)
	hash, _ := identity.HashPassword(password)
	account := func(name, personType, personID, role string) (string, string) {
		t.Helper()
		var uid string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash, person_type, person_id)
			VALUES ($1, $2::text, $2::text, 'active', $3, $4, $5) RETURNING id::text`, s.tenantID, name, hash, personType, personID).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = $3`, s.tenantID, uid, role); err != nil {
			t.Fatal(err)
		}
		return uid, s.signIn(t, name).AccessToken
	}
	parentOf := func(name, kid string, noAccess bool) (string, string) {
		g := mk("/guardians", fmt.Sprintf(`{"name":%q,"phone":"9876543210"}`, name))
		link := mk("/student-guardians", fmt.Sprintf(`{"studentId":%q,"guardianId":%q,"relation":"mother"}`, kid, g))
		if noAccess {
			if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE id = $1`, link); err != nil {
				t.Fatal(err)
			}
		}
		return account(name, "guardian", g, "parent")
	}
	w.mumID, w.mum = parentOf("ashamum", asha, false)
	w.ashaDadID, _ = parentOf("ashadad", asha, true)
	w.dadID, w.dad = parentOf("meeradad", meera, false)
	w.ashaSelfID, w.ashaSelf = account("asha", "student", asha, "student")
	if _, err := s.adm.Exec(bg, `UPDATE users SET email = 'mum@example.test' WHERE id = $1`, w.mumID); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w circularWorld) post(t *testing.T, tok, body string, want int) circularItem {
	t.Helper()
	r := w.s.call("POST", "/circulars", tok, body)
	if r.Code != want {
		t.Fatalf("create %s = %d %s, want %d", body, r.Code, r.Body, want)
	}
	if want != http.StatusCreated {
		return circularItem{}
	}
	return decode[circularItem](t, r)
}

func circularBody(kind string, ids []string, extra string) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = fmt.Sprintf("%q", id)
	}
	return fmt.Sprintf(`{"title":"Sports day","body":"Sports day is on Friday. Wear the house colours.","channels":["in_app"],"audienceKind":%q,"audienceIds":[%s]%s}`,
		kind, strings.Join(quoted, ","), extra)
}

func (w circularWorld) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := w.s.adm.QueryRow(bg, sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCircularsFollowPermissionsModuleAndFieldRules: the Admin writes; a view-only role reads (403 on writes); the
// Accountant, a user with no role and the parent and student accounts are refused; a school without the Communication
// module answers 404; bad fields are 400 with the field named.
func TestCircularsFollowPermissionsModuleAndFieldRules(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	nobody := s.signIn(t, "nobody").AccessToken
	if _, err := s.adm.Exec(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'herald', 'herald')`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code) SELECT $1, id, 'com.circulars.view' FROM roles WHERE tenant_id = $1 AND code = 'herald'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	hash, _ := identity.HashPassword(password)
	var viewerID string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'vera', 'vera', 'active', $2) RETURNING id::text`, s.tenantID, hash).Scan(&viewerID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = 'herald'`, s.tenantID, viewerID); err != nil {
		t.Fatal(err)
	}
	vera := s.signIn(t, "vera").AccessToken
	c := w.post(t, w.boss, circularBody("everyone", nil, ""), http.StatusCreated)
	if c.Status != "draft" || c.Importance != "normal" || c.ReachedCount != 0 || c.Title != "Sports day" {
		t.Errorf("created = %+v", c)
	}
	if r := s.call("GET", "/circulars", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.Code)
	}
	for name, tok := range map[string]string{"accountant": w.acct, "nobody": nobody} {
		for _, call := range [][3]string{{"GET", "/circulars", ""}, {"GET", "/circulars/" + c.ID, ""}, {"GET", "/circulars/channels", ""},
			{"POST", "/circulars", circularBody("everyone", nil, "")}, {"PUT", "/circulars/" + c.ID, circularBody("everyone", nil, "")},
			{"DELETE", "/circulars/" + c.ID, ""}} {
			if r := s.call(call[0], call[1], tok, call[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, call[0], call[1], r.Code)
			}
		}
	}
	// parent and student accounts hold com.*.view, but for their children or themselves: a scope this service cannot
	// apply. A student is refused (403); a parent, whose scope list is empty, is narrowed to nothing (an empty list, 404
	// on one). Neither can write.
	if r := s.call("GET", "/circulars", w.mum, ""); r.Code != http.StatusOK || len(decode[circularPage](t, r).Items) != 0 {
		t.Errorf("parent list = %d %s, want empty", r.Code, r.Body)
	}
	if r := s.call("GET", "/circulars/"+c.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("parent get = %d, want 404", r.Code)
	}
	for _, path := range []string{"/circulars", "/circulars/" + c.ID} {
		if r := s.call("GET", path, w.ashaSelf, ""); r.Code != http.StatusForbidden {
			t.Errorf("student GET %s = %d, want 403", path, r.Code)
		}
	}
	for name, tok := range map[string]string{"parent": w.mum, "student": w.ashaSelf} {
		for _, call := range [][3]string{{"POST", "/circulars", circularBody("everyone", nil, "")}, {"PUT", "/circulars/" + c.ID, circularBody("everyone", nil, "")},
			{"DELETE", "/circulars/" + c.ID, ""}} {
			if r := s.call(call[0], call[1], tok, call[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, call[0], call[1], r.Code)
			}
		}
	}
	// view-only: reads, no writes
	if r := s.call("GET", "/circulars", vera, ""); r.Code != http.StatusOK || len(decode[circularPage](t, r).Items) != 1 {
		t.Errorf("view-only list = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/circulars/"+c.ID, vera, ""); r.Code != http.StatusOK {
		t.Errorf("view-only get = %d", r.Code)
	}
	w.post(t, vera, circularBody("everyone", nil, ""), http.StatusForbidden)
	for _, call := range [][3]string{{"PUT", "/circulars/" + c.ID, circularBody("everyone", nil, "")}, {"DELETE", "/circulars/" + c.ID, ""}} {
		if r := s.call(call[0], call[1], vera, call[2]); r.Code != http.StatusForbidden {
			t.Errorf("view-only %s %s = %d, want 403", call[0], call[1], r.Code)
		}
	}
	// the registrar holds com.*.* school-wide
	if r := s.call("GET", "/circulars", w.clerk, ""); r.Code != http.StatusOK {
		t.Errorf("registrar list = %d", r.Code)
	}
	// unknown id
	if r := s.call("GET", "/circulars/00000000-0000-0000-0000-000000000001", w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("unknown = %d", r.Code)
	}

	// field rules
	var otherRole string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'accountant'`, s.tenantID).Scan(&otherRole); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"title":        strings.Replace(circularBody("everyone", nil, ""), `"Sports day"`, `"  "`, 1),
		"channels":     strings.Replace(circularBody("everyone", nil, ""), `["in_app"]`, `[]`, 1),
		"channelsBad":  strings.Replace(circularBody("everyone", nil, ""), `["in_app"]`, `["sms"]`, 1),
		"importance":   circularBody("everyone", nil, `,"importance":"loudest"`),
		"audienceKind": circularBody("nobody", nil, ""),
		"audienceIds":  circularBody("roles", nil, ""),
		"everyoneIds":  circularBody("everyone", []string{otherRole}, ""),
		"missingRole":  circularBody("roles", []string{"00000000-0000-0000-0000-000000000001"}, ""),
		"wrongKind":    circularBody("class_sections", []string{otherRole}, ""), // a role id is not a class section
		"summary":      circularBody("everyone", nil, fmt.Sprintf(`,"summary":%q`, strings.Repeat("s", 201))),
	} {
		r := s.call("POST", "/circulars", w.boss, body)
		field := strings.TrimSuffix(strings.TrimSuffix(name, "Bad"), "Ids")
		if name == "everyoneIds" || name == "missingRole" || name == "wrongKind" {
			field = "audienceIds"
		}
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), field) {
			t.Errorf("%s = %d %s, want 400 naming %s", name, r.Code, r.Body, field)
		}
	}

	// channels endpoint: email is available because the stack has a mail queue
	r := s.call("GET", "/circulars/channels", w.boss, "")
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"code":"email"`) || !strings.Contains(r.Body.String(), `"available":true`) {
		t.Errorf("channels = %d %s", r.Code, r.Body)
	}

	// every change is in the audit trail
	if r := s.call("PUT", "/circulars/"+c.ID, w.boss, circularBody("class_sections", []string{w.x.mapA, w.x.mapB}, `,"importance":"urgent"`)); r.Code != http.StatusOK ||
		len(decode[circularItem](t, r).AudienceIds) != 2 || decode[circularItem](t, r).Importance != "urgent" {
		t.Errorf("update = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/circulars/"+c.ID, w.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete draft = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/circulars/"+c.ID, w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted = %d, want 404", r.Code)
	}
	for _, action := range []string{"circulars.create", "circulars.update", "circulars.delete"} {
		if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = $1 AND resource_id = $2`, action, c.ID); n != 1 {
			t.Errorf("%s audit rows = %d, want 1", action, n)
		}
	}

	// the Communication module is off: the circulars do not exist for this school
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'com'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/circulars", w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("module off = %d, want 404", r.Code)
	}
}

// TestTeachersSendOnlyToTheirOwnClassSections: the Teacher role holds com.*.* for class sections. A teacher sees and
// writes only circulars addressed to class sections assigned to them; everything else answers as if it did not
// exist, and an audience outside their sections is refused.
func TestTeachersSendOnlyToTheirOwnClassSections(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	// no class section assigned yet: sees nothing and may send nowhere
	if r := s.call("GET", "/circulars", w.tina, ""); r.Code != http.StatusOK || len(decode[circularPage](t, r).Items) != 0 {
		t.Errorf("unassigned list = %d %s", r.Code, r.Body)
	}
	w.post(t, w.tina, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusBadRequest)
	if r := s.call("POST", "/scope-assignments", w.boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, w.x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	mine := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	other := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapB}, ""), http.StatusCreated)
	both := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA, w.x.mapB}, ""), http.StatusCreated)
	all := w.post(t, w.boss, circularBody("everyone", nil, ""), http.StatusCreated)
	if r := s.call("GET", "/circulars", w.tina, ""); r.Code != http.StatusOK || len(decode[circularPage](t, r).Items) != 1 || decode[circularPage](t, r).Items[0].ID != mine.ID {
		t.Errorf("teacher list = %d %s, want only the circular for section A", r.Code, r.Body)
	}
	if r := s.call("GET", "/circulars/"+mine.ID, w.tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher own GET = %d", r.Code)
	}
	for name, c := range map[string]circularItem{"other section": other, "both sections": both, "everyone": all} {
		for _, call := range [][3]string{{"GET", "/circulars/" + c.ID, ""}, {"PUT", "/circulars/" + c.ID, circularBody("class_sections", []string{w.x.mapA}, "")},
			{"DELETE", "/circulars/" + c.ID, ""}} {
			if r := s.call(call[0], call[1], w.tina, call[2]); r.Code != http.StatusNotFound {
				t.Errorf("teacher %s %s %s = %d, want 404", call[0], name, call[1], r.Code)
			}
		}
	}
	// what a teacher writes must stay inside their sections
	w.post(t, w.tina, circularBody("class_sections", []string{w.x.mapB}, ""), http.StatusBadRequest)
	w.post(t, w.tina, circularBody("class_sections", []string{w.x.mapA, w.x.mapB}, ""), http.StatusBadRequest)
	w.post(t, w.tina, circularBody("everyone", nil, ""), http.StatusBadRequest)
	own := w.post(t, w.tina, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	if r := s.call("PUT", "/circulars/"+own.ID, w.tina, circularBody("class_sections", []string{w.x.mapB}, "")); r.Code != http.StatusBadRequest {
		t.Errorf("teacher moves a circular to another section = %d, want 400", r.Code)
	}
	// N5: a colleague's (here the Admin's) draft for the teacher's own section is readable but not changeable or deletable
	if r := s.call("GET", "/circulars/"+mine.ID, w.tina, ""); r.Code != http.StatusOK {
		t.Errorf("teacher reads the Admin's circular for their section = %d", r.Code)
	}
	if r := s.call("PUT", "/circulars/"+mine.ID, w.tina, circularBody("class_sections", []string{w.x.mapA}, `,"importance":"urgent"`)); r.Code != http.StatusNotFound {
		t.Errorf("teacher edits a circular they did not create = %d, want 404", r.Code)
	}
	if r := s.call("DELETE", "/circulars/"+mine.ID, w.tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher deletes a circular they did not create = %d, want 404", r.Code)
	}
	if got := decode[circularItem](t, s.call("GET", "/circulars/"+mine.ID, w.boss, "")); got.Importance != "normal" {
		t.Errorf("the refused edit changed the circular: %+v", got)
	}
	if r := s.call("PUT", "/circulars/"+mine.ID, w.boss, circularBody("class_sections", []string{w.x.mapA}, `,"importance":"urgent"`)); r.Code != http.StatusOK {
		t.Errorf("the creator's edit = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/circulars/"+own.ID, w.tina, circularBody("class_sections", []string{w.x.mapA}, `,"importance":"important"`)); r.Code != http.StatusOK {
		t.Errorf("teacher edits their own draft = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/circulars/"+own.ID, w.tina, ""); r.Code != http.StatusNoContent {
		t.Errorf("teacher deletes their own draft = %d %s", r.Code, r.Body)
	}
}

// TestCircularsNeedAMailQueueForEmail: without a mail server the channels list says email is unavailable and writing a
// circular that uses it is refused on channels.
func TestCircularsNeedAMailQueueForEmail(t *testing.T) {
	w := newCircularWorld(t)
	svc := circulars.Service{DB: w.s.pool} // no mail queue
	for _, c := range svc.Channels() {
		if (c.Code == "email") == c.Available {
			t.Errorf("channel %+v", c)
		}
	}
	ctx := tenancy.WithTenant(bg, tenancy.Tenant{ID: w.s.tenantID, Code: "demo", Name: "Demo", Status: "live"})
	in := circulars.Input{Title: "t", Body: "b", Channels: []string{"email"}, AudienceKind: "everyone"}
	var fe crud.FieldErrors
	if _, err := svc.Create(ctx, audit.Actor{}, in); !errors.As(err, &fe) || fe[0].Field != "channels" {
		t.Errorf("create with email and no queue = %v, want a channels error", err)
	}
}

// TestCircularTablesAreIsolatedByInstitute: row-level security hides circulars from a connection with no institute.
func TestCircularTablesAreIsolatedByInstitute(t *testing.T) {
	w := newCircularWorld(t)
	w.post(t, w.boss, circularBody("everyone", nil, ""), http.StatusCreated)
	var n int
	if err := w.s.pool.QueryRow(bg, `SELECT count(*) FROM circulars`).Scan(&n); err != nil || n != 0 {
		t.Errorf("circulars visible with no institute = %d (%v), want 0", n, err)
	}
}

// TestCircularAuditKeepsNoNoticeText: the audit trail records that a notice was written, changed or deleted, with its
// size and audience kind, and never its title, body or audience ids.
func TestCircularAuditKeepsNoNoticeText(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	if r := s.call("PUT", "/circulars/"+c.ID, w.boss, circularBody("class_sections", []string{w.x.mapA}, `,"importance":"urgent"`)); r.Code != http.StatusOK {
		t.Fatalf("update = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/circulars/"+c.ID, w.boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.Code, r.Body)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE resource_type = 'circular' AND resource_id = $1 AND action LIKE 'circulars.%'`, c.ID); n != 3 {
		t.Fatalf("audit rows for the circular = %d, want 3 (create, update, delete)", n)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE resource_id = $1 AND (coalesce(before::text, '') || coalesce(after::text, '')) ~* 'Sports day|house colours|audienceIds|title"|body"'`, c.ID); n != 0 {
		t.Errorf("%d audit rows hold the notice text or audience ids", n)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = 'circulars.create' AND resource_id = $1 AND after->>'audienceKind' = 'class_sections' AND (after->>'audienceCount')::int = 1 AND (after->>'bodyLen')::int > 0`, c.ID); n != 1 {
		t.Errorf("the create row lacks the metadata summary")
	}
}

// TestCircularAudienceFromAnotherInstituteIsRejected: a role or class-section id that belongs to another institute is
// refused as not found in both audience kinds, and nothing is written.
func TestCircularAudienceFromAnotherInstituteIsRejected(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	var other, role, year, class, sec, mapping string
	for _, q := range []struct {
		dst *string
		sql string
	}{
		{&other, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`},
		{&role, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'herald', 'Herald') RETURNING id::text`},
		{&year, `INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'Y1', 'Y', current_date - 30, current_date + 300) RETURNING id::text`},
		{&class, `INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'V', 'Class 5') RETURNING id::text`},
		{&sec, `INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'A', 'A') RETURNING id::text`},
	} {
		var err error
		if q.dst == &other {
			err = s.adm.QueryRow(bg, q.sql).Scan(q.dst)
		} else {
			err = s.adm.QueryRow(bg, q.sql, other).Scan(q.dst)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO class_section_mappings (tenant_id, year_id, class_id, section_id) VALUES ($1, $2, $3, $4) RETURNING id::text`, other, year, class, sec).Scan(&mapping); err != nil {
		t.Fatal(err)
	}
	before := w.count(t, `SELECT count(*) FROM circulars`)
	w.post(t, w.boss, circularBody("roles", []string{role}, ""), http.StatusBadRequest)
	w.post(t, w.boss, circularBody("class_sections", []string{mapping}, ""), http.StatusBadRequest)
	w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA, mapping}, ""), http.StatusBadRequest)
	// the same on update
	ok := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	if r := s.call("PUT", "/circulars/"+ok.ID, w.boss, circularBody("class_sections", []string{mapping}, "")); r.Code != http.StatusBadRequest {
		t.Errorf("update to another institute's class section = %d, want 400", r.Code)
	}
	if n := w.count(t, `SELECT count(*) FROM circulars`); n != before+1 {
		t.Errorf("circulars = %d, want %d (only the valid one)", n, before+1)
	}
}
