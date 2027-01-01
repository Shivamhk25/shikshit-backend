package apiv1_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/circulars"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/jobs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// TestCircularsAreDeliveredToTheAudienceOnlyOnce: publishing fixes who is reached, notifies each of them in the app,
// queues an email for those with an address and marks the circular sent. Class sections reach the children enrolled
// there and the parents linked to them (not a link marked "no access", not the other section); roles reach their
// holders; everyone reaches every active account. A sent circular cannot be changed, published again or deleted.
func TestCircularsAreDeliveredToTheAudienceOnlyOnce(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	inbox := func(user string) int {
		return w.count(t, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = $1 AND n.kind = 'com.circular'`, user)
	}

	// class section A, in app and by email
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, `,"importance":"urgent","summary":"Friday"`), http.StatusCreated)
	upd := strings.Replace(circularBody("class_sections", []string{w.x.mapA}, `,"importance":"urgent","summary":"Friday"`), `["in_app"]`, `["in_app","email"]`, 1)
	if r := s.call("PUT", "/circulars/"+c.ID, w.boss, upd); r.Code != http.StatusOK {
		t.Fatalf("update draft = %d %s", r.Code, r.Body)
	}
	r := s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, "")
	sent := decode[circularItem](t, r)
	if r.Code != http.StatusOK || sent.Status != "sent" || sent.SentAt == nil || sent.ReachedCount != 2 {
		t.Fatalf("publish = %d %s, want sent to 2 (Asha's mother and Asha)", r.Code, r.Body)
	}
	for user, want := range map[string]int{"ashamum": 1, "asha": 1, "ashadad": 0, "meeradad": 0, "boss": 0, "tina": 0} {
		if got := inbox(user); got != want {
			t.Errorf("%s has %d notifications, want %d", user, got, want)
		}
	}
	if n := w.count(t, `SELECT count(*) FROM circular_recipients WHERE owner_id = $1`, c.ID); n != 2 {
		t.Errorf("recipients = %d, want 2", n)
	}
	var title, body string
	if err := s.adm.QueryRow(bg, `SELECT n.title, n.body FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'ashamum' AND n.kind = 'com.circular'`).Scan(&title, &body); err != nil || title != "Sports day" || body != "Friday" {
		t.Errorf("notification = %q / %q (%v), want the title and the summary", title, body, err)
	}
	// one email: only the mother has an address
	rec := &recordingSender{}
	worker := &jobs.Worker{DB: s.pool, Handlers: s.mail.Handlers(rec)}
	for {
		ran, err := worker.RunOnce(bg)
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			break
		}
	}
	if len(rec.sent) != 1 || rec.sent[0].To != "mum@example.test" || rec.sent[0].Subject != "Sports day" || !strings.Contains(rec.sent[0].Text, "house colours") {
		t.Errorf("emails = %+v, want one to the mother", rec.sent)
	}

	// fixed once sent
	if r := s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "not_draft") {
		t.Errorf("publish twice = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/circulars/"+c.ID, w.boss, upd); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "not_draft") {
		t.Errorf("edit sent = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/circulars/"+c.ID, w.boss, ""); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already_sent") {
		t.Errorf("delete sent = %d %s", r.Code, r.Body)
	}
	if inbox("ashamum") != 1 {
		t.Errorf("a second publish notified again")
	}
	// the audit trail has the write and the delivery, and the delivery does not copy the text or the people
	for _, action := range []string{"circulars.create", "circulars.update", "circulars.send"} {
		if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = $1 AND resource_id = $2`, action, c.ID); n != 1 {
			t.Errorf("%s audit rows = %d, want 1", action, n)
		}
	}
	if n := w.count(t, `SELECT count(*) FROM audit_log WHERE action = 'circulars.send' AND (after::text LIKE '%Sports%' OR after::text LIKE '%ashamum%')`); n != 0 {
		t.Errorf("the send audit row holds text or names")
	}

	// a role reaches its holders
	var acctRole string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'accountant'`, s.tenantID).Scan(&acctRole); err != nil {
		t.Fatal(err)
	}
	rc := w.post(t, w.boss, circularBody("roles", []string{acctRole}, ""), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+rc.ID+"/publish", w.boss, ""); decode[circularItem](t, r).ReachedCount != 1 || inbox("acct") != 1 {
		t.Errorf("role delivery = %s, acct has %d", r.Body, inbox("acct"))
	}
	// everyone reaches every active account, and not a disabled one
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'disabled' WHERE username = 'meeradad'`); err != nil {
		t.Fatal(err)
	}
	active := w.count(t, `SELECT count(*) FROM users WHERE status = 'active' AND deleted_at IS NULL`)
	ec := w.post(t, w.boss, circularBody("everyone", nil, ""), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+ec.ID+"/publish", w.boss, ""); decode[circularItem](t, r).ReachedCount != active || inbox("meeradad") != 0 {
		t.Errorf("everyone = %s, want %d", r.Body, active)
	}
	// section B: Meera has no account, so only her father is reached (once he is active again)
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'active' WHERE username = 'meeradad'`); err != nil {
		t.Fatal(err)
	}
	// those were in the app only: no email was queued for them, though the mother has an address
	if n := w.count(t, `SELECT count(*) FROM jobs WHERE kind = 'messaging.email' AND status = 'queued'`); n != 0 {
		t.Errorf("%d emails queued for in-app-only circulars", n)
	}
	bc := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapB}, ""), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+bc.ID+"/publish", w.boss, ""); decode[circularItem](t, r).ReachedCount != 1 {
		t.Errorf("section B = %s, want Meera's father only (Meera has no account)", r.Body)
	}
}

// TestScheduledCircularsGoOutOnceAndNotWhenDeleted: a circular with a send time ahead is scheduled, not delivered; the
// job delivers it once; deleting a scheduled circular stops it. A draft can be deleted.
func TestScheduledCircularsGoOutOnceAndNotWhenDeleted(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	later := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	run := func() {
		t.Helper()
		if _, err := s.adm.Exec(bg, `UPDATE jobs SET run_after = now() - interval '1 minute' WHERE kind = $1 AND status = 'queued'`, circulars.JobSend); err != nil {
			t.Fatal(err)
		}
		wk := &jobs.Worker{DB: s.pool, Handlers: circulars.Service{DB: s.pool, Mail: s.mail}.Handlers()}
		for {
			ran, err := wk.RunOnce(bg)
			if err != nil {
				t.Fatal(err)
			}
			if !ran {
				return
			}
		}
	}
	mums := func() int {
		return w.count(t, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'ashamum' AND n.kind = 'com.circular'`)
	}
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, fmt.Sprintf(`,"sendAt":%q`, later)), http.StatusCreated)
	r := s.call("POST", "/circulars/"+c.ID+"/publish", w.boss, "")
	if got := decode[circularItem](t, r); r.Code != http.StatusOK || got.Status != "scheduled" || got.SentAt != nil || mums() != 0 {
		t.Fatalf("schedule = %d %s, mother has %d notifications", r.Code, r.Body, mums())
	}
	if r := s.call("PUT", "/circulars/"+c.ID, w.boss, circularBody("everyone", nil, "")); r.Code != http.StatusConflict {
		t.Errorf("edit scheduled = %d, want 409 not_draft", r.Code)
	}
	run()
	run() // a second pass finds nothing left to do
	if got := decode[circularItem](t, s.call("GET", "/circulars/"+c.ID, w.boss, "")); got.Status != "sent" || got.ReachedCount != 2 || mums() != 1 {
		t.Errorf("after the job: %+v, mother has %d notifications, want sent to 2 and 1 notification", got, mums())
	}
	// a job that runs for a circular that was sent already, or deleted, does nothing
	d := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapA}, fmt.Sprintf(`,"sendAt":%q`, later)), http.StatusCreated)
	s.call("POST", "/circulars/"+d.ID+"/publish", w.boss, "")
	if r := s.call("DELETE", "/circulars/"+d.ID, w.boss, ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete scheduled = %d %s", r.Code, r.Body)
	}
	// and a second job for the circular that was already sent (a duplicate or a retry)
	if _, err := s.adm.Exec(bg, `INSERT INTO jobs (tenant_id, kind, payload) VALUES ($1, $2, jsonb_build_object('id', $3::text))`, s.tenantID, circulars.JobSend, c.ID); err != nil {
		t.Fatal(err)
	}
	run()
	if mums() != 1 {
		t.Errorf("a deleted or already sent circular was delivered again")
	}
	if n := w.count(t, `SELECT count(*) FROM jobs WHERE kind = $1 AND status <> 'done'`, circulars.JobSend); n != 0 {
		t.Errorf("%d circular jobs did not finish cleanly", n)
	}
	draft := w.post(t, w.boss, circularBody("everyone", nil, ""), http.StatusCreated)
	if r := s.call("DELETE", "/circulars/"+draft.ID, w.boss, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete draft = %d", r.Code)
	}
	if r := s.call("GET", "/circulars/"+draft.ID, w.boss, ""); r.Code != http.StatusNotFound {
		t.Errorf("deleted draft = %d, want 404", r.Code)
	}
}

// TestPublishingFollowsPermissionsAndScope: publishing needs com.circulars.edit; a view-only role, the Accountant and a
// parent are refused; a teacher publishes only a circular for their own class sections (404 otherwise); a school without
// a mail queue cannot publish a circular that uses email (409 channel_unavailable) and nothing is delivered.
func TestPublishingFollowsPermissionsAndScope(t *testing.T) {
	w := newCircularWorld(t)
	s := w.s
	c := w.post(t, w.boss, circularBody("class_sections", []string{w.x.mapB}, ""), http.StatusCreated)
	for name, tok := range map[string]string{"accountant": w.acct, "parent": w.mum, "student": w.ashaSelf} {
		if r := s.call("POST", "/circulars/"+c.ID+"/publish", tok, ""); r.Code != http.StatusForbidden {
			t.Errorf("%s publish = %d, want 403", name, r.Code)
		}
	}
	var tinaID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM users WHERE tenant_id = $1 AND username = 'tina'`, s.tenantID).Scan(&tinaID); err != nil {
		t.Fatal(err)
	}
	if r := s.call("POST", "/scope-assignments", w.boss, fmt.Sprintf(`{"userId":%q,"scopeType":"class_section","scopeRef":%q}`, tinaID, w.x.mapA)); r.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/circulars/"+c.ID+"/publish", w.tina, ""); r.Code != http.StatusNotFound {
		t.Errorf("teacher publishes another section's circular = %d, want 404", r.Code)
	}
	own := w.post(t, w.tina, circularBody("class_sections", []string{w.x.mapA}, ""), http.StatusCreated)
	if r := s.call("POST", "/circulars/"+own.ID+"/publish", w.tina, ""); r.Code != http.StatusOK || decode[circularItem](t, r).ReachedCount != 2 {
		t.Errorf("teacher publishes to their section = %d %s, want 2 reached", r.Code, r.Body)
	}
	if n := w.count(t, `SELECT count(*) FROM circular_recipients WHERE owner_id = $1`, c.ID); n != 0 {
		t.Errorf("refused publishes delivered %d", n)
	}

	svc := circulars.Service{DB: s.pool} // no mail queue
	ctx := tenancy.WithTenant(bg, tenancy.Tenant{ID: s.tenantID, Code: "demo", Name: "Demo", Status: "live"})
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO circulars (tenant_id, title, body, channels, audience_kind) VALUES ($1, 'x', 'y', ARRAY['email'], 'everyone') RETURNING id::text`, s.tenantID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var conflict resource.ConflictError
	if _, err := svc.Publish(ctx, audit.Actor{}, id); !errors.As(err, &conflict) || conflict.Code != "channel_unavailable" {
		t.Errorf("publish with email and no queue = %v, want channel_unavailable", err)
	}
	if n := w.count(t, `SELECT count(*) FROM circular_recipients WHERE owner_id = $1`, id); n != 0 {
		t.Errorf("recipients = %d, want 0", n)
	}
}
