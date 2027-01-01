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
	// a teacher changes only what they created: the Admin's draft for the same section answers 404
	for _, c := range [][3]string{{"PUT", "/instant-messages/" + m.ID, messageBody("class_sections", []string{w.x.mapA}, "")}, {"POST", "/instant-messages/" + m.ID + "/publish", ""}, {"DELETE", "/instant-messages/" + m.ID, ""}} {
		if r := s.call(c[0], c[1], w.tina, c[2]); r.Code != http.StatusNotFound {
			t.Errorf("teacher %s %s on a colleague's message = %d, want 404", c[0], c[1], r.Code)
		}
	}
	mine := create(w.tina, messageBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	r := s.call("POST", "/instant-messages/"+mine.ID+"/publish", w.tina, "")
	if got := decode[circularItem](t, r); r.Code != http.StatusOK || got.Status != "sent" || got.ReachedCount != 2 {
		t.Fatalf("publish = %d %s", r.Code, r.Body)
	}
	var title, link string
	if err := s.adm.QueryRow(bg, `SELECT n.title, n.link FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'ashamum' AND n.kind = 'com.instant_message'`).Scan(&title, &link); err != nil ||
		title != "New message" || link != "/me/instant-messages/"+mine.ID {
		t.Errorf("notification = %q %q (%v)", title, link, err)
	}
	if r := s.call("DELETE", "/instant-messages/"+mine.ID, w.boss, ""); r.Code != http.StatusConflict {
		t.Errorf("delete sent = %d, want 409", r.Code)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = 'instant_messages.send' AND resource_id = $1`, mine.ID); n != 1 {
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

// TestRecipientsReadTheFullInstantMessageSentToThem: a parent and a student read a message delivered to them through
// GET /me/instant-messages/{id} (an empty headline comes back as "New message"); drafts and scheduled messages, another
// section's parent, a guardian link marked "no access" and another institute's message answer 404; the staff route stays
// closed to them; the audit trail holds no text, for the message or its writes.
func TestRecipientsReadTheFullInstantMessageSentToThem(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	m := decode[circularItem](t, s.call("POST", "/instant-messages", w.boss, messageBody("class_sections", []string{w.x.mapA}, "")))
	if r := s.call("GET", "/me/instant-messages/"+m.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("draft read = %d, want 404", r.Code)
	}
	if r := s.call("POST", "/instant-messages/"+m.ID+"/publish", w.boss, ""); r.Code != http.StatusOK {
		t.Fatalf("publish = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/instant-messages/"+m.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("parent on the staff route = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/instant-messages/"+m.ID, w.ashaSelf, ""); r.Code != http.StatusForbidden {
		t.Errorf("student on the staff route = %d, want 403", r.Code)
	}
	for name, tok := range map[string]string{"parent": w.mum, "student": w.ashaSelf} {
		r := s.call("GET", "/me/instant-messages/"+m.ID, tok, "")
		got := decode[myCircular](t, r)
		if r.Code != http.StatusOK || got.ID != m.ID || got.Title != "New message" || got.Body != "School closes at noon today." || got.SentAt == "" || got.ReadAt == nil {
			t.Fatalf("%s read = %d %s", name, r.Code, r.Body)
		}
		for _, leak := range []string{"audienceIds", "audienceKind", "reachedCount", "channels"} {
			if strings.Contains(r.Body.String(), leak) {
				t.Errorf("%s read shows %s", name, leak)
			}
		}
	}
	for name, tok := range map[string]string{"section B parent": w.dad, "no-access guardian": s.signIn(t, "ashadad").AccessToken} {
		if r := s.call("GET", "/me/instant-messages/"+m.ID, tok, ""); r.Code != http.StatusNotFound {
			t.Errorf("%s read = %d, want 404", name, r.Code)
		}
	}
	// a circular id is not a message id
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, "")
	if r := s.call("GET", "/me/instant-messages/"+c.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("circular id on the message route = %d, want 404", r.Code)
	}
	// scheduled
	sc := decode[circularItem](t, s.call("POST", "/instant-messages", w.boss, messageBody("class_sections", []string{w.x.mapA}, `,"sendAt":"`+time.Now().Add(48*time.Hour).UTC().Format(time.RFC3339)+`"`)))
	s.call("POST", "/instant-messages/"+sc.ID+"/publish", w.boss, "")
	if r := s.call("GET", "/me/instant-messages/"+sc.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("scheduled read = %d, want 404", r.Code)
	}
	// another institute
	var other, user, id string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'rivalmum', 'Rival', 'active') RETURNING id::text`, other).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO instant_messages (tenant_id, body, channels, audience_kind, status, sent_at) VALUES ($1, 'Rival text', ARRAY['in_app'], 'everyone', 'sent', now()) RETURNING id::text`, other).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO instant_message_recipients (tenant_id, owner_id, user_id) VALUES ($1, $2, $3)`, other, id, user); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/me/instant-messages/"+id, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("other institute's message = %d, want 404", r.Code)
	}
	// links and audit
	var link string
	if err := s.adm.QueryRow(bg, `SELECT n.link FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'ashamum' AND n.kind = 'com.instant_message'`).Scan(&link); err != nil || link != "/me/instant-messages/"+m.ID {
		t.Errorf("parent link = %q (%v)", link, err)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = 'instant_messages.read' AND resource_id = $1`, m.ID); n != 2 {
		t.Errorf("read audit rows = %d, want 2 (parent and student)", n)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE resource_id = $1 AND (coalesce(before::text, '') || coalesce(after::text, '')) ~* 'closes at noon|audienceIds'`, m.ID); n != 0 {
		t.Errorf("%d audit rows hold the message text or audience ids", n)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE resource_id = $1 AND action = 'instant_messages.create' AND (after->>'bodyLen')::int > 0`, m.ID); n != 1 {
		t.Errorf("the create row lacks the metadata summary")
	}
}
