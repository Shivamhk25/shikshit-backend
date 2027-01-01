package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/instantmessages"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/jobs"
)

func messageBody(kind string, ids []string, extra string) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = fmt.Sprintf("%q", id)
	}
	return fmt.Sprintf(`{"body":"School closes at noon today.","channels":["in_app"],"audienceKind":%q,"audienceIds":[%s]%s}`, kind, strings.Join(quoted, ","), extra)
}

// TestInstantMessagesFollowPermissionsAndScope: the Admin writes and sends; a role with only com.instant_messages.view
// reads and gets 403 on every write; a circulars-only role is refused; the Accountant and a user with no role are
// refused; a teacher works only with their own class sections (404 otherwise, 400 on another section); the module off
// answers 404. The headline is optional and the message is at most 1000 characters.
func TestInstantMessagesFollowPermissionsAndScope(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	hash, _ := identity.HashPassword(password)
	for user, perm := range map[string]string{"vera": "com.instant_messages.view", "cira": "com.circulars.view"} {
		var uid, rid string
		if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, $2::text, $2::text) RETURNING id::text`, s.tenantID, user+"_role").Scan(&rid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code) VALUES ($1, $2, $3)`, s.tenantID, rid, perm); err != nil {
			t.Fatal(err)
		}
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, s.tenantID, user, hash).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`, s.tenantID, uid, rid); err != nil {
			t.Fatal(err)
		}
	}
	vera, cira, nobody := s.signIn(t, "vera").AccessToken, s.signIn(t, "cira").AccessToken, s.signIn(t, "nobody").AccessToken

	create := func(tok, body string, want int) circularItem {
		t.Helper()
		r := s.call("POST", "/instant-messages", tok, body)
		if r.Code != want {
			t.Fatalf("create %s = %d %s, want %d", body, r.Code, r.Body, want)
		}
		if want != http.StatusCreated {
			return circularItem{}
		}
		return decode[circularItem](t, r)
	}
	m := create(w.boss, messageBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	if m.Title != "" || m.Status != "draft" {
		t.Errorf("created = %+v", m)
	}
	writes := [][3]string{{"POST", "/instant-messages", messageBody("everyone", nil, "")}, {"PUT", "/instant-messages/" + m.ID, messageBody("everyone", nil, "")},
		{"POST", "/instant-messages/" + m.ID + "/publish", ""}, {"DELETE", "/instant-messages/" + m.ID, ""}}
	for name, tok := range map[string]string{"accountant": w.acct, "nobody": nobody, "circulars only": cira} {
		for _, c := range append([][3]string{{"GET", "/instant-messages", ""}, {"GET", "/instant-messages/" + m.ID, ""}, {"GET", "/instant-messages/channels", ""}}, writes...) {
			if r := s.call(c[0], c[1], tok, c[2]); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, c[0], c[1], r.Code)
			}
		}
	}
	if r := s.call("GET", "/instant-messages", vera, ""); r.Code != http.StatusOK || len(decode[circularPage](t, r).Items) != 1 {
		t.Errorf("view-only list = %d %s", r.Code, r.Body)
	}
	for _, c := range writes {
		if r := s.call(c[0], c[1], vera, c[2]); r.Code != http.StatusForbidden {
			t.Errorf("view-only %s %s = %d, want 403", c[0], c[1], r.Code)
		}
	}
	if r := s.call("GET", "/instant-messages/channels", w.boss, ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"code":"in_app"`) {
		t.Errorf("channels = %d %s", r.Code, r.Body)
	}
	for name, body := range map[string]string{
		"body":     strings.Replace(messageBody("everyone", nil, ""), "School closes at noon today.", strings.Repeat("x", 1001), 1),
		"title":    messageBody("everyone", nil, fmt.Sprintf(`,"title":%q`, strings.Repeat("h", 121))),
		"channels": strings.Replace(messageBody("everyone", nil, ""), `["in_app"]`, `[]`, 1),
	} {
		if r := s.call("POST", "/instant-messages", w.boss, body); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), name) {
			t.Errorf("%s = %d %s, want 400 naming it", name, r.Code, r.Body)
		}
	}

	// a teacher: own class sections only
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", w.boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, w.x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	other := create(w.boss, messageBody("class_sections", []string{w.x.mapB}, ""), http.StatusCreated)
	if r := s.call("GET", "/instant-messages", w.tina, ""); len(decode[circularPage](t, r).Items) != 1 {
		t.Errorf("teacher list = %s, want only section A's message", r.Body)
	}
	for _, c := range [][2]string{{"GET", "/instant-messages/" + other.ID}, {"POST", "/instant-messages/" + other.ID + "/publish"}, {"DELETE", "/instant-messages/" + other.ID}} {
		if r := s.call(c[0], c[1], w.tina, ""); r.Code != http.StatusNotFound {
			t.Errorf("teacher %s %s = %d, want 404", c[0], c[1], r.Code)
		}
	}
	create(w.tina, messageBody("class_sections", []string{w.x.mapB}, ""), http.StatusBadRequest)
	create(w.tina, messageBody("everyone", nil, ""), http.StatusBadRequest)

	// sending: no headline, so the inbox says "New message"; section A reaches Asha and her mother
	r := s.call("POST", "/instant-messages/"+m.ID+"/publish", w.tina, "")
	if got := decode[circularItem](t, r); r.Code != http.StatusOK || got.Status != "sent" || got.ReachedCount != 2 {
		t.Fatalf("publish = %d %s", r.Code, r.Body)
	}
	var title, link string
	if err := s.adm.QueryRow(bg, `SELECT n.title, n.link FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'ashamum' AND n.kind = 'com.instant_message'`).Scan(&title, &link); err != nil ||
		title != "New message" || link != "/instant-messages/"+m.ID {
		t.Errorf("notification = %q %q (%v)", title, link, err)
	}
	if r := s.call("DELETE", "/instant-messages/"+m.ID, w.boss, ""); r.Code != http.StatusConflict {
		t.Errorf("delete sent = %d, want 409", r.Code)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = 'instant_messages.send' AND resource_id = $1`, m.ID); n != 1 {
		t.Errorf("send audit rows = %d", n)
	}

	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'com'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/instant-messages", w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("module off = %d, want 404", r.Code)
	}
}

// TestScheduledInstantMessagesGoOutOnce: "send it later" schedules the message; the job delivers it once.
func TestScheduledInstantMessagesGoOutOnce(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	r := s.call("POST", "/instant-messages", w.boss, messageBody("class_sections", []string{w.x.mapA}, fmt.Sprintf(`,"title":"Early closing","sendAt":%q`, later)))
	m := decode[circularItem](t, r)
	if r := s.call("POST", "/instant-messages/"+m.ID+"/publish", w.boss, ""); decode[circularItem](t, r).Status != "scheduled" {
		t.Fatalf("publish = %s, want scheduled", r.Body)
	}
	inbox := func() int {
		return w.count(t, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'ashamum' AND n.kind = 'com.instant_message' AND n.title = 'Early closing'`)
	}
	if inbox() != 0 {
		t.Fatal("delivered before its time")
	}
	for i := 0; i < 2; i++ {
		if _, err := s.adm.Exec(bg, `UPDATE jobs SET run_after = now() - interval '1 minute' WHERE kind = $1 AND status = 'queued'`, instantmessages.JobSend); err != nil {
			t.Fatal(err)
		}
		wk := &jobs.Worker{DB: s.pool, Handlers: instantmessages.Service{DB: s.pool, Mail: s.mail}.Handlers()}
		for {
			ran, err := wk.RunOnce(bg)
			if err != nil {
				t.Fatal(err)
			}
			if !ran {
				break
			}
		}
	}
	if got := decode[circularItem](t, s.call("GET", "/instant-messages/"+m.ID, w.boss, "")); got.Status != "sent" || inbox() != 1 {
		t.Errorf("after the job: %+v, inbox %d", got, inbox())
	}
}
