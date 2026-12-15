package apiv1_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/accessreview"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

type loginPage struct {
	Items []struct {
		UserID        *string `json:"userId"`
		Outcome       string  `json:"outcome"`
		Method        string  `json:"method"`
		FailureReason *string `json:"failureReason"`
		IP            *string `json:"ip"`
		UserAgent     *string `json:"userAgent"`
	} `json:"items"`
	NetworkVisible bool `json:"networkVisible"`
}

type reviewPage struct {
	Items []struct {
		UserID               string   `json:"userId"`
		Username             string   `json:"username"`
		Roles                []string `json:"roles"`
		PermissionCount      int      `json:"permissionCount"`
		SensitivePermissions []string `json:"sensitivePermissions"`
		Dormant              bool     `json:"dormant"`
		LastSignInAt         *string  `json:"lastSignInAt"`
		LastDecision         *string  `json:"lastDecision"`
	} `json:"items"`
}

// reviewer adds a user with the given permissions only (no Admin wildcard).
func (s usersStack) reviewer(t *testing.T, name string, perms ...string) string {
	t.Helper()
	alpha := s.tenant["alpha"]
	var uid, rid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash)
		SELECT $1, $2::text, $2::text, 'active', password_hash FROM users WHERE username = 'plain' AND tenant_id = $1 RETURNING id::text`, alpha, name).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, $2::text, $2::text) RETURNING id::text`, alpha, "r_"+name).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	for _, p := range perms {
		if _, err := s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code) VALUES ($1, $2::uuid, $3)`, alpha, rid, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2::uuid, $3::uuid)`, alpha, uid, rid); err != nil {
		t.Fatal(err)
	}
	s.ids[name] = uid
	return uid
}

func TestAccessReviewPermissionMatrix(t *testing.T) {
	s := newUsersStack(t)
	s.reviewer(t, "viewer", "iam.access_review.view")
	s.reviewer(t, "netviewer", "iam.access_review.view", "iam.login_network.view")
	s.reviewer(t, "decider", "iam.access_review.decide")
	tok := map[string]string{}
	for _, u := range []string{"admin", "plain", "manager", "viewer", "netviewer", "decider"} {
		tok[u] = s.signIn(t, alphaHost, u, password)
	}
	decide := `{"decision":"keep"}`
	uid := s.ids["plain"]
	cases := []struct {
		user                 string
		list, history, decid int
	}{
		{"plain", 403, 403, 403},
		{"manager", 403, 403, 403}, // iam.users.* is not access review
		{"viewer", 200, 200, 403},
		{"netviewer", 200, 200, 403},
		{"decider", 403, 403, 201},
		{"admin", 200, 200, 201},
	}
	for _, c := range cases {
		want(t, s.do(http.MethodGet, alphaHost, "/access-review", tok[c.user], ""), c.list, "")
		want(t, s.do(http.MethodGet, alphaHost, "/login-history", tok[c.user], ""), c.history, "")
		want(t, s.do(http.MethodPost, alphaHost, "/access-review/"+uid+"/decisions", tok[c.user], decide), c.decid, "")
	}
	for _, p := range []string{"/access-review", "/login-history"} {
		want(t, s.do(http.MethodGet, alphaHost, p, "", ""), http.StatusUnauthorized, "")
	}
}

func TestLoginHistoryRecordsMasksAndAudits(t *testing.T) {
	s := newUsersStack(t)
	s.reviewer(t, "viewer", "iam.access_review.view")
	s.reviewer(t, "netviewer", "iam.access_review.view", "iam.login_network.view")
	// A failed attempt for a known user and one for an unknown name.
	want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("plain", "wrong-pass-1")), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("nobody", "wrong-pass-1")), http.StatusUnauthorized, "")
	viewer := s.signIn(t, alphaHost, "viewer", password)
	net := s.signIn(t, alphaHost, "netviewer", password)

	rec := s.do(http.MethodGet, alphaHost, "/login-history?outcome=failure", viewer, "")
	want(t, rec, http.StatusOK, "")
	p := decode[loginPage](t, rec)
	if len(p.Items) != 2 || p.NetworkVisible {
		t.Fatalf("failures = %+v", p)
	}
	unknown := 0
	for _, e := range p.Items {
		if e.IP != nil || e.UserAgent != nil {
			t.Fatalf("network details leaked without iam.login_network.view: %+v", e)
		}
		if e.FailureReason == nil || *e.FailureReason != "invalid_credentials" || e.Outcome != "failure" {
			t.Fatalf("event = %+v", e)
		}
		if e.UserID == nil {
			unknown++
		}
	}
	if unknown != 1 {
		t.Fatalf("expected one event for the unknown name, got %d", unknown)
	}
	// One user, successes only.
	rec = s.do(http.MethodGet, alphaHost, "/login-history?outcome=success&userId="+s.ids["viewer"], viewer, "")
	if p = decode[loginPage](t, rec); len(p.Items) != 1 || p.Items[0].Method != "password" {
		t.Fatalf("per-user history = %s", rec.Body)
	}
	// Network details show with the permission and the read reaches data_access_log.
	var before int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE resource_type = 'sign_in_event'`).Scan(&before)
	rec = s.do(http.MethodGet, alphaHost, "/login-history", net, "")
	p = decode[loginPage](t, rec)
	if !p.NetworkVisible || len(p.Items) == 0 {
		t.Fatalf("netviewer page = %s", rec.Body)
	}
	var after int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM data_access_log WHERE resource_type = 'sign_in_event'`).Scan(&after)
	if after != before+1 {
		t.Fatalf("data_access_log rows %d -> %d", before, after)
	}
	var audits int
	_ = s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'login_history.list'`).Scan(&audits)
	if audits < 3 {
		t.Fatalf("login_history.list audit rows = %d", audits)
	}
	// The window is bounded.
	want(t, s.do(http.MethodGet, alphaHost, "/login-history?from=2020-01-01T00:00:00Z&to=2020-12-31T00:00:00Z", viewer, ""), http.StatusBadRequest, "")
	want(t, s.do(http.MethodGet, alphaHost, "/login-history?from=2020-02-01T00:00:00Z&to=2020-01-01T00:00:00Z", viewer, ""), http.StatusBadRequest, "")
	// Another institute sees none of it.
	beta := s.signIn(t, betaHost, "betaadmin", password)
	rec = s.do(http.MethodGet, betaHost, "/login-history?outcome=failure", beta, "")
	if p = decode[loginPage](t, rec); len(p.Items) != 0 {
		t.Fatalf("beta saw alpha events: %s", rec.Body)
	}
	// Events are append-only for the application role.
	if _, err := s.app.Exec(bg, `DELETE FROM sign_in_events`); err == nil {
		t.Fatal("application role could delete sign-in events")
	}
}

func TestAccessReviewReport(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	// "plain" signed in long ago; "manager" never signed in and was created long ago.
	if _, err := s.adm.Exec(bg, `UPDATE users SET last_login_at = now() - interval '200 days' WHERE username = 'plain'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET created_at = now() - interval '300 days' WHERE username = 'manager'`); err != nil {
		t.Fatal(err)
	}
	get := func(q string) reviewPage {
		rec := s.do(http.MethodGet, alphaHost, "/access-review"+q, admin, "")
		want(t, rec, http.StatusOK, "")
		return decode[reviewPage](t, rec)
	}
	names := func(p reviewPage) string {
		var n []string
		for _, i := range p.Items {
			n = append(n, i.Username)
		}
		return strings.Join(n, ",")
	}
	all := get("")
	byName := map[string]int{}
	for i, it := range all.Items {
		byName[it.Username] = i
	}
	a, m := all.Items[byName["admin"]], all.Items[byName["manager"]]
	// Report matches role and permission data: manager holds exactly the three iam.users grants.
	if m.PermissionCount != 3 || len(m.Roles) != 1 || m.Roles[0] != "User manager" || len(m.SensitivePermissions) != 0 {
		t.Fatalf("manager row = %+v", m)
	}
	var catalog, sensitive int
	_ = s.adm.QueryRow(bg, `SELECT count(*), count(*) FILTER (WHERE sensitive) FROM permissions`).Scan(&catalog, &sensitive)
	if a.PermissionCount != catalog || len(a.SensitivePermissions) != sensitive || sensitive == 0 {
		t.Fatalf("admin row = %d perms (catalog %d), %d sensitive (want %d)", a.PermissionCount, catalog, len(a.SensitivePermissions), sensitive)
	}
	if a.LastSignInAt == nil || a.Dormant {
		t.Fatalf("admin just signed in: %+v", a)
	}
	// Dormant filter: 200 days ago and never-signed-in-for-300-days are dormant at 90 days; not at 400.
	if got := names(get("?dormant=true")); !strings.Contains(got, "plain") || !strings.Contains(got, "manager") || strings.Contains(got, "admin") || strings.Contains(got, "betaadmin") {
		t.Fatalf("dormant = %s", got)
	}
	if got := names(get("?dormant=true&dormantDays=250")); got != "manager" {
		t.Fatalf("dormant at 250 days = %s", got)
	}
	if got := names(get("?dormant=true&dormantDays=400")); got != "" {
		t.Fatalf("dormant at 400 days = %s", got)
	}
	if got := names(get("?sensitive=true")); got != "admin" {
		t.Fatalf("sensitive = %s", got)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/access-review?dormantDays=0", admin, ""), http.StatusBadRequest, "")

	// A decision is recorded, shows as the latest, and is audited without the note.
	want(t, s.do(http.MethodPost, alphaHost, "/access-review/"+s.ids["plain"]+"/decisions", admin, `{"decision":"revoke","note":"left the school"}`), http.StatusCreated, "")
	want(t, s.do(http.MethodPost, alphaHost, "/access-review/"+s.ids["plain"]+"/decisions", admin, `{"decision":"maybe"}`), http.StatusBadRequest, "")
	want(t, s.do(http.MethodPost, alphaHost, "/access-review/00000000-0000-0000-0000-000000000000/decisions", admin, `{"decision":"keep"}`), http.StatusNotFound, "")
	want(t, s.do(http.MethodPost, alphaHost, "/access-review/"+s.ids["betaadmin"]+"/decisions", admin, `{"decision":"keep"}`), http.StatusNotFound, "")
	p := get("?q=plain")
	if len(p.Items) != 1 || p.Items[0].LastDecision == nil || *p.Items[0].LastDecision != "revoke" {
		t.Fatalf("plain row = %+v", p.Items)
	}
	var after []byte
	if err := s.adm.QueryRow(bg, `SELECT after FROM audit_log WHERE action = 'access_review.decide'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "left the school") || !strings.Contains(string(after), "revoke") {
		t.Fatalf("audit after = %s", after)
	}
	// Decisions cannot be rewritten.
	if _, err := s.app.Exec(bg, `UPDATE access_review_decisions SET decision = 'keep'`); err == nil {
		t.Fatal("application role could change a decision")
	}
}

// countingDB counts statements so the report can be shown to use a fixed number, not one per user.
type countingDB struct {
	tenancy.Beginner
	n *atomic.Int64
}

func (c countingDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := c.Beginner.Begin(ctx)
	return countingTx{tx, c.n}, err
}

type countingTx struct {
	pgx.Tx
	n *atomic.Int64
}

func (c countingTx) Exec(ctx context.Context, sql string, a ...any) (pgconn.CommandTag, error) {
	c.n.Add(1)
	return c.Tx.Exec(ctx, sql, a...)
}

func (c countingTx) Query(ctx context.Context, sql string, a ...any) (pgx.Rows, error) {
	c.n.Add(1)
	return c.Tx.Query(ctx, sql, a...)
}

func TestAccessReviewQueryCountIsFixed(t *testing.T) {
	s := newUsersStack(t)
	var n atomic.Int64
	svc := accessreview.Service{DB: countingDB{s.app, &n}}
	ctx := tenancy.WithTenant(bg, tenancy.Tenant{ID: s.tenant["alpha"], Code: "alpha", Name: "alpha", Status: "live"})
	q := crud.ListQuery{Page: 1, Size: 50, OrderBy: accessreview.SortKeys["displayName"]}
	a := audit.Actor{Source: "api"}
	count := func() int64 {
		n.Store(0)
		if _, err := svc.List(ctx, a, q, accessreview.ReviewFilter{DormantDays: 90}); err != nil {
			t.Fatal(err)
		}
		return n.Load()
	}
	small := count()
	for i := 0; i < 20; i++ {
		s.reviewer(t, "extra"+string(rune('a'+i)), "iam.users.view", "stu.*.view")
	}
	if big := count(); big != small {
		t.Fatalf("statements grew with users: %d -> %d", small, big)
	}
}
