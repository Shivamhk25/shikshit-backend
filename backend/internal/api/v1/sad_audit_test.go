package apiv1_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type auditPageOut struct {
	Items []struct {
		ID          int64   `json:"id"`
		InstituteID *string `json:"instituteId"`
		Action      string  `json:"action"`
	} `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

type accessPageOut struct {
	Items []struct {
		ID     int64    `json:"id"`
		UserID string   `json:"userId"`
		Fields []string `json:"fields"`
	} `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

var auditBase = time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)

// seedAudit writes five alpha audit rows (one minute apart, two at the same instant), one beta row and three reads.
func (s usersStack) seedAudit(t *testing.T) {
	t.Helper()
	ins := func(tenant, action string, at time.Time) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `INSERT INTO audit_log (tenant_id, occurred_at, actor_type, actor_id, source, action, resource_type, resource_id, before, after, ip, user_agent)
			VALUES ($1::uuid, $2, 'user', $3::uuid, 'web', $4, 'student', '42', '{"phone":"SECRET-PII"}', '{"phone":"SECRET-PII"}', '10.1.2.3', 'agent-xyz')`,
			tenant, at, s.ids["admin"], action); err != nil {
			t.Fatal(err)
		}
	}
	a, b := s.tenant["alpha"], s.tenant["beta"]
	ins(a, "students.create", auditBase)
	ins(a, "students.update", auditBase.Add(time.Minute))
	ins(a, "students.update", auditBase.Add(2*time.Minute))
	ins(a, "students.update", auditBase.Add(2*time.Minute)) // same instant: the id breaks the tie
	ins(a, "students.delete", auditBase.Add(3*time.Minute))
	ins(b, "students.create", auditBase.Add(time.Minute))
	for i := 0; i < 3; i++ {
		if _, err := s.adm.Exec(bg, `INSERT INTO data_access_log (tenant_id, occurred_at, user_id, resource_type, resource_id, fields, purpose)
			VALUES ($1::uuid, $2, $3::uuid, 'student', '42', '{medical}', 'care')`, a, auditBase.Add(time.Duration(i)*time.Minute), s.ids["admin"]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO data_access_log (tenant_id, occurred_at, user_id, resource_type, fields) VALUES ($1::uuid, $2, $3::uuid, 'student', '{}')`,
		b, auditBase, s.ids["admin"]); err != nil {
		t.Fatal(err)
	}
}

func auditRange(extra string) string {
	q := url.Values{"from": {auditBase.Add(-time.Hour).Format(time.RFC3339)}, "to": {auditBase.Add(time.Hour).Format(time.RFC3339)}}
	return "?" + q.Encode() + extra
}

func TestPlatformAuditNeedsAPlatformUser(t *testing.T) {
	s := newUsersStack(t)
	for _, p := range []string{"/platform/audit/events", "/platform/audit/data-access"} {
		want(t, s.do(http.MethodGet, console, p+auditRange(""), "", ""), http.StatusUnauthorized, "")
	}
	// an institute admin's token is not a platform token
	want(t, s.do(http.MethodGet, console, "/platform/audit/events"+auditRange(""), s.signIn(t, alphaHost, "admin", password), ""), http.StatusUnauthorized, "")
}

func TestPlatformAuditRangeAndPageRules(t *testing.T) {
	s := newUsersStack(t)
	tok := s.platformToken(t)
	at := func(d time.Duration) string { return url.QueryEscape(auditBase.Add(d).Format(time.RFC3339)) }
	for name, qs := range map[string]string{
		"too wide":       "?from=" + at(0) + "&to=" + at(32*24*time.Hour),
		"backwards":      "?from=" + at(time.Hour) + "&to=" + at(0),
		"empty":          "?from=" + at(0) + "&to=" + at(0),
		"bad cursor":     "?from=" + at(0) + "&to=" + at(time.Hour) + "&cursor=zzz",
		"bad institute":  "?from=" + at(0) + "&to=" + at(time.Hour) + "&instituteId=nope",
		"limit too high": "?from=" + at(0) + "&to=" + at(time.Hour) + "&limit=101",
	} {
		for _, p := range []string{"/platform/audit/events", "/platform/audit/data-access"} {
			if rec := s.do(http.MethodGet, console, p+qs, tok, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("%s %s = %d %s, want 400", name, p, rec.Code, rec.Body)
			}
		}
	}
	want(t, s.do(http.MethodGet, console, "/platform/audit/events?from="+at(0), tok, ""), http.StatusBadRequest, "")
	rec := s.do(http.MethodGet, console, "/platform/audit/events?from="+at(0)+"&to="+at(31*24*time.Hour), tok, "")
	want(t, rec, http.StatusOK, "")
	rec = s.do(http.MethodGet, console, "/platform/audit/events?from="+at(0)+"&to="+at(32*24*time.Hour), tok, "")
	if !strings.Contains(rec.Body.String(), "range_too_wide") {
		t.Fatalf("too wide: %s", rec.Body)
	}
}

func TestPlatformAuditKeysetPaging(t *testing.T) {
	s := newUsersStack(t)
	s.seedAudit(t)
	tok := s.platformToken(t)
	inst := "&instituteId=" + s.tenant["alpha"]
	seen := map[int64]bool{}
	var order []string
	cursor := ""
	for page := 0; page < 10; page++ {
		rec := s.do(http.MethodGet, console, "/platform/audit/events"+auditRange(inst+"&limit=2"+cursor), tok, "")
		want(t, rec, http.StatusOK, "")
		p := decode[auditPageOut](t, rec)
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Fatalf("row %d returned twice", it.ID)
			}
			seen[it.ID] = true
			order = append(order, it.Action)
			if it.InstituteID == nil || *it.InstituteID != s.tenant["alpha"] {
				t.Fatalf("row from another institute: %+v", it)
			}
		}
		if p.NextCursor == nil {
			break
		}
		cursor = "&cursor=" + url.QueryEscape(*p.NextCursor)
	}
	if len(seen) != 5 || order[0] != "students.delete" || order[4] != "students.create" {
		t.Fatalf("paging saw %d rows, order %v", len(seen), order)
	}
	// all institutes, and the action filter
	rec := s.do(http.MethodGet, console, "/platform/audit/events"+auditRange("&action=students.create"), tok, "")
	if p := decode[auditPageOut](t, rec); len(p.Items) != 2 {
		t.Fatalf("students.create across institutes = %d rows", len(p.Items))
	}
	// a range that excludes everything
	rec = s.do(http.MethodGet, console, fmt.Sprintf("/platform/audit/events?from=%s&to=%s", url.QueryEscape(auditBase.Add(2*time.Hour).Format(time.RFC3339)), url.QueryEscape(auditBase.Add(3*time.Hour).Format(time.RFC3339))), tok, "")
	if p := decode[auditPageOut](t, rec); len(p.Items) != 0 || p.NextCursor != nil {
		t.Fatalf("empty range = %+v", p)
	}
}

func TestPlatformAuditNeverReturnsSnapshotsOrDevice(t *testing.T) {
	s := newUsersStack(t)
	s.seedAudit(t)
	tok := s.platformToken(t)
	rec := s.do(http.MethodGet, console, "/platform/audit/events"+auditRange(""), tok, "")
	want(t, rec, http.StatusOK, "")
	for _, leak := range []string{"SECRET-PII", "10.1.2.3", "agent-xyz", "before", "after"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("response leaks %q: %s", leak, rec.Body)
		}
	}
}

func TestPlatformDataAccessListIsAuditedAndPaged(t *testing.T) {
	s := newUsersStack(t)
	s.seedAudit(t)
	tok := s.platformToken(t)
	rec := s.do(http.MethodGet, console, "/platform/audit/data-access"+auditRange("&instituteId="+s.tenant["alpha"]+"&limit=2"), tok, "")
	want(t, rec, http.StatusOK, "")
	p := decode[accessPageOut](t, rec)
	if len(p.Items) != 2 || p.NextCursor == nil || p.Items[0].Fields[0] != "medical" {
		t.Fatalf("page 1 = %s", rec.Body)
	}
	rec = s.do(http.MethodGet, console, "/platform/audit/data-access"+auditRange("&instituteId="+s.tenant["alpha"]+"&limit=2&cursor="+url.QueryEscape(*p.NextCursor)), tok, "")
	if p2 := decode[accessPageOut](t, rec); len(p2.Items) != 1 || p2.NextCursor != nil || p2.Items[0].ID == p.Items[0].ID || p2.Items[0].ID == p.Items[1].ID {
		t.Fatalf("page 2 = %s", rec.Body)
	}
	rec = s.do(http.MethodGet, console, "/platform/audit/data-access"+auditRange(""), tok, "")
	if all := decode[accessPageOut](t, rec); len(all.Items) != 4 {
		t.Fatalf("all institutes = %d rows, want 4", len(all.Items))
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'sad.audit.data_access.read' AND actor_type = 'platform_user' AND resource_type = 'data_access_log'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("audited reads = %d (%v), want 3", n, err)
	}
	// the event list itself is not audited (it holds no personal data)
	s.do(http.MethodGet, console, "/platform/audit/events"+auditRange(""), tok, "")
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'sad.audit.data_access.read'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("events read was audited: %d", n)
	}
}

// An institute's own role still sees only its own sensitive reads: the new policy is for the platform tier only.
func TestDataAccessLogStaysTenantScopedForInstitutes(t *testing.T) {
	s := newUsersStack(t)
	s.seedAudit(t)
	var n int
	tx, err := s.app.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(bg)
	if _, err := tx.Exec(bg, `SELECT set_config('app.tenant_id', $1, true)`, s.tenant["beta"]); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(bg, `SELECT count(*) FROM data_access_log`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("beta sees %d reads (%v), want its own 1", n, err)
	}
}
