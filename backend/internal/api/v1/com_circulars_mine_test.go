package apiv1_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

type myCircular struct {
	ID, Title, Body, Importance string
	Summary, ReadAt             *string
	SentAt                      string
}

// TestRecipientsReadTheFullCircularSentToThem: a parent and a student read the text of a circular delivered to them
// through GET /me/circulars/{id}, which the class-section scoped staff route refuses them; the first read sets readAt;
// a person it was not delivered to (another section's parent, a guardian link marked "no access", staff), a draft, a
// scheduled circular, a deleted one, a malformed id and a circular of another institute all answer 404.
func TestRecipientsReadTheFullCircularSentToThem(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, `,"importance":"urgent","summary":"Friday"`), http.StatusCreated)
	// a draft is not readable by anyone, even a future recipient
	for _, tok := range []string{w.mum, w.ashaSelf, w.boss} {
		if r := s.call("GET", "/me/circulars/"+c.ID, tok, ""); r.Code != http.StatusNotFound {
			t.Errorf("draft read = %d, want 404", r.Code)
		}
	}
	if r := s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, ""); r.Code != http.StatusOK {
		t.Fatalf("publish = %d %s", r.Code, r.Body)
	}
	// the staff route stays closed to parents and students: com.circulars.view is not widened
	for name, want := range map[string]int{"parent": http.StatusNotFound, "student": http.StatusForbidden} {
		tok := map[string]string{"parent": w.mum, "student": w.ashaSelf}[name]
		if r := s.call("GET", "/circulars/"+c.ID, tok, ""); r.Code != want {
			t.Errorf("%s GET /circulars/{id} = %d, want %d", name, r.Code, want)
		}
	}
	for name, tok := range map[string]string{"parent": w.mum, "student": w.ashaSelf} {
		r := s.call("GET", "/me/circulars/"+c.ID, tok, "")
		m := decode[myCircular](t, r)
		if r.Code != http.StatusOK || m.ID != c.ID || m.Title != "Sports day" || !strings.Contains(m.Body, "house colours") || m.Importance != "urgent" ||
			m.Summary == nil || *m.Summary != "Friday" || m.SentAt == "" {
			t.Fatalf("%s read = %d %s", name, r.Code, r.Body)
		}
		for _, leak := range []string{"audienceIds", "audienceKind", "reachedCount", "channels"} {
			if strings.Contains(r.Body.String(), leak) {
				t.Errorf("%s read shows %s", name, leak)
			}
		}
		if name == "parent" && m.ReadAt == nil {
			t.Errorf("first read has no readAt")
		}
	}
	if n := w.count(t, `SELECT count(*) FROM circular_recipients r JOIN users u ON u.id = r.user_id WHERE r.owner_id = $1 AND r.read_at IS NOT NULL AND u.username IN ('ashamum', 'asha')`, c.ID); n != 2 {
		t.Errorf("read_at set for %d recipients, want 2", n)
	}
	second := decode[myCircular](t, s.call("GET", "/me/circulars/"+c.ID, w.mum, ""))
	first := second.ReadAt
	var stored time.Time
	if err := s.adm.QueryRow(bg, `SELECT r.read_at FROM circular_recipients r JOIN users u ON u.id = r.user_id WHERE r.owner_id = $1 AND u.username = 'ashamum'`, c.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	got, err := time.Parse(time.RFC3339Nano, *first)
	if first == nil || err != nil || got.Sub(stored).Abs() > time.Millisecond {
		t.Errorf("a second read moved readAt: %v vs %v", first, stored)
	}

	// not delivered: the other section's parent, the parent whose link is "no access", staff and a malformed id
	for name, tok := range map[string]string{"section B parent": w.dad, "boss": w.boss, "teacher": w.tina} {
		if r := s.call("GET", "/me/circulars/"+c.ID, tok, ""); r.Code != http.StatusNotFound && r.Code != http.StatusForbidden {
			t.Errorf("%s read = %d, want 404 (or 403 for a role without self-service)", name, r.Code)
		}
	}
	if r := s.call("GET", "/me/circulars/"+c.ID, w.dad, ""); r.Code != http.StatusNotFound {
		t.Errorf("another section's parent = %d, want 404", r.Code)
	}
	if n := w.count(t, `SELECT count(*) FROM circular_recipients r JOIN users u ON u.id = r.user_id WHERE r.owner_id = $1 AND u.username = 'ashadad'`, c.ID); n != 0 {
		t.Errorf("the no-access guardian was delivered to")
	}
	hash := s.signIn(t, "ashadad").AccessToken
	if r := s.call("GET", "/me/circulars/"+c.ID, hash, ""); r.Code != http.StatusNotFound {
		t.Errorf("no-access guardian read = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/me/circulars/not-an-id", w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("malformed id = %d, want 404", r.Code)
	}
	if r := s.call("GET", "/me/circulars/"+c.ID, "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("no token = %d, want 401", r.Code)
	}

	// scheduled: delivered to nobody yet
	sc := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, `,"sendAt":"`+time.Now().Add(48*time.Hour).UTC().Format(time.RFC3339)+`"`), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+sc.ID+"/publish", w.boss, ""); r.Code != http.StatusOK || decode[circularItem](t, r).Status != "scheduled" {
		t.Fatalf("schedule = %d %s", r.Code, r.Body)
	}
	if r := s.call("GET", "/me/circulars/"+sc.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("scheduled read = %d, want 404", r.Code)
	}
	// a recipient row that exists for a notice that is not sent does not open it (belt and braces)
	if _, err := s.adm.Exec(bg, `INSERT INTO circular_recipients (tenant_id, owner_id, user_id) VALUES ($1, $2, $3)`, s.tenantID, sc.ID, w.mumID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/me/circulars/"+sc.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("scheduled read with a stray recipient row = %d, want 404", r.Code)
	}

	// deleted after delivery: gone
	if _, err := s.adm.Exec(bg, `UPDATE circulars SET deleted_at = now() WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/me/circulars/"+c.ID, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted read = %d, want 404", r.Code)
	}
}

// TestCircularOfAnotherInstituteIsNotReadable: a recipient row and a sent circular of another institute are invisible,
// and the audit row of a recipient read holds no text.
func TestCircularOfAnotherInstituteIsNotReadable(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	var other, user, id string
	if err := s.adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ('rival', 'Rival School') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, 'rivalmum', 'Rival', 'active') RETURNING id::text`, other).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO circulars (tenant_id, title, body, channels, audience_kind, status, sent_at) VALUES ($1, 'Secret', 'Rival text', ARRAY['in_app'], 'everyone', 'sent', now()) RETURNING id::text`, other).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO circular_recipients (tenant_id, owner_id, user_id) VALUES ($1, $2, $3)`, other, id, user); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{w.mum, w.boss} {
		if r := s.call("GET", "/me/circulars/"+id, tok, ""); r.Code != http.StatusNotFound && r.Code != http.StatusForbidden {
			t.Errorf("other institute's circular = %d %s", r.Code, r.Body)
		}
	}
	if r := s.call("GET", "/me/circulars/"+id, w.mum, ""); r.Code != http.StatusNotFound {
		t.Errorf("other institute's circular for a parent = %d, want 404", r.Code)
	}

	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, "")
	s.call("GET", "/me/circulars/"+c.ID, w.mum, "")
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = 'circulars.read' AND resource_id = $1 AND actor_id = $2::uuid`, c.ID, w.mumID); n != 1 {
		t.Errorf("read audit rows = %d, want 1", n)
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE resource_id = $1 AND (coalesce(before::text, '') || coalesce(after::text, '')) ~* 'Sports day|house colours'`, c.ID); n != 0 {
		t.Errorf("%d audit rows hold the notice text", n)
	}
}

// TestNotificationLinksPointFamiliesAtTheirOwnRoute: a parent or student is sent to /me/circulars/{id}, which they can
// open; staff are sent to the staff route.
func TestNotificationLinksPointFamiliesAtTheirOwnRoute(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	c := w.post(t, w.boss, circularBody("everyone", nil, ""), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, ""); r.Code != http.StatusOK {
		t.Fatalf("publish = %d %s", r.Code, r.Body)
	}
	link := func(user string) string {
		var l string
		if err := s.adm.QueryRow(bg, `SELECT n.link FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = $1 AND n.kind = 'com.circular'`, user).Scan(&l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	for _, u := range []string{"ashamum", "asha", "meeradad"} {
		if got := link(u); got != "/me/circulars/"+c.ID {
			t.Errorf("%s link = %q", u, got)
		}
	}
	for _, u := range []string{"boss", "tina", "acct"} {
		if got := link(u); got != "/circulars/"+c.ID {
			t.Errorf("%s link = %q", u, got)
		}
	}
}

// TestTeachersPublishOnlyTheirOwnCirculars: a colleague's draft for the teacher's own class section cannot be
// published by the teacher (404, nothing delivered); its creator can.
func TestTeachersPublishOnlyTheirOwnCirculars(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", w.boss, `{"userId":"`+tinaID+`","scopeType":"class_section","scopeRef":"`+w.x.mapA+`"}`); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+c.ID+"/publish", w.tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher publishes a colleague's circular = %d, want 404", r.Code)
	}
	if n := w.count(t, `SELECT count(*) FROM circular_recipients WHERE owner_id = $1`, c.ID); n != 0 {
		t.Errorf("a refused publish delivered to %d", n)
	}
	if r := s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, ""); r.Code != http.StatusOK {
		t.Errorf("creator publishes = %d %s", r.Code, r.Body)
	}
}
