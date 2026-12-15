package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type delegationRow struct {
	ID, GranteeID, Status, Reason string
}

// delegFixture adds to the users stack: "lender" (may lend; holds iam.roles.view and stu.students.view for one class
// section), "grantee" (nothing), and roles "viewer" (iam.roles.view), "wide" (iam.users.edit) and "wide_students"
// (stu.students.view for the whole institute).
type delegFixture struct {
	s                           usersStack
	lender, grantee, admin      string // tokens
	viewerRole, wideRole, wideS string // role ids
	lenderRole                  string
}

func newDelegFixture(t *testing.T) delegFixture {
	t.Helper()
	s := newUsersStack(t)
	alpha := s.tenant["alpha"]
	hash, err := identity.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.adm.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, u := range []string{"lender", "grantee"} {
		var id string
		if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash)
			VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, alpha, u, hash).Scan(&id); err != nil {
			t.Fatal(err)
		}
		s.ids[u] = id
	}
	f := delegFixture{s: s}
	mkRole := func(code string, grants ...[2]string) string {
		var id string
		if err := s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, $2::text, $2::text) RETURNING id::text`, alpha, code).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for _, g := range grants {
			exec(`INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2::uuid, $3, $4)`, alpha, id, g[0], g[1])
		}
		return id
	}
	f.lenderRole = mkRole("lender", [2]string{"iam.delegations.view", "tenant"}, [2]string{"iam.delegations.create", "tenant"},
		[2]string{"iam.delegations.delete", "tenant"}, [2]string{"iam.roles.view", "tenant"}, [2]string{"stu.students.view", "class_section"})
	exec(`INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2::uuid, $3::uuid)`, alpha, s.ids["lender"], f.lenderRole)
	exec(`INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref) VALUES ($1, $2::uuid, 'class_section', 'cs-1')`, alpha, s.ids["lender"])
	f.viewerRole = mkRole("viewer", [2]string{"iam.roles.view", "tenant"})
	f.wideRole = mkRole("wide", [2]string{"iam.users.edit", "tenant"})
	f.wideS = mkRole("wide_students", [2]string{"stu.students.view", "tenant"})
	f.admin = s.signIn(t, alphaHost, "admin", password)
	f.lender = s.signIn(t, alphaHost, "lender", password)
	f.grantee = s.signIn(t, alphaHost, "grantee", password)
	return f
}

func (f delegFixture) body(grantee, role string, start, end time.Duration, reason string) string {
	b := fmt.Sprintf(`{"granteeId":%q,"roleId":%q,"endsAt":%q,"reason":%q`, f.s.ids[grantee], role, time.Now().Add(end).UTC().Format(time.RFC3339Nano), reason)
	if start != 0 {
		b += fmt.Sprintf(`,"startsAt":%q`, time.Now().Add(start).UTC().Format(time.RFC3339Nano))
	}
	return b + "}"
}

// lend creates a delegation as the token's owner and returns the response code and the new id.
func (f delegFixture) lend(t *testing.T, token, grantee, role string, start, end time.Duration) (int, string) {
	t.Helper()
	rec := f.s.do(http.MethodPost, alphaHost, "/access-delegations", token, f.body(grantee, role, start, end, "Covering leave"))
	if rec.Code != http.StatusCreated {
		return rec.Code, ""
	}
	return rec.Code, decode[delegationRow](t, rec).ID
}

func (f delegFixture) rolesStatus(token string) int {
	return f.s.do(http.MethodGet, alphaHost, "/roles", token, "").Code
}

func (f delegFixture) audits(t *testing.T, action string) int {
	t.Helper()
	return f.s.countWhere(t, `SELECT count(*) FROM audit_log WHERE action = $1`, action)
}

func TestTemporaryAccessWorksThenIsRevokedEarly(t *testing.T) {
	f := newDelegFixture(t)
	want(t, f.s.do(http.MethodGet, alphaHost, "/roles", f.grantee, ""), http.StatusForbidden, "")
	code, id := f.lend(t, f.lender, "grantee", f.viewerRole, 0, time.Hour)
	if code != http.StatusCreated {
		t.Fatalf("lend: %d", code)
	}
	if got := f.rolesStatus(f.grantee); got != http.StatusOK {
		t.Fatalf("grantee with temporary access: %d", got)
	}
	if f.audits(t, "iam.delegation.use") == 0 {
		t.Fatal("use of a delegation was not audited")
	}
	if f.audits(t, "iam.delegation.grant") != 1 {
		t.Fatal("grant was not audited")
	}
	want(t, f.s.do(http.MethodDelete, alphaHost, "/access-delegations/"+id, f.lender, ""), http.StatusNoContent, "")
	if got := f.rolesStatus(f.grantee); got != http.StatusForbidden {
		t.Fatalf("after revoke: %d", got)
	}
	if f.audits(t, "iam.delegation.revoke") != 1 {
		t.Fatal("revoke was not audited")
	}
	want(t, f.s.do(http.MethodDelete, alphaHost, "/access-delegations/"+id, f.lender, ""), http.StatusNotFound, "")
	rec := f.s.do(http.MethodGet, alphaHost, "/access-delegations?status=revoked", f.lender, "")
	if items := decode[itemsOut[delegationRow]](t, rec).Items; len(items) != 1 || items[0].Status != "revoked" {
		t.Fatalf("revoked list: %+v", items)
	}
}

// The end time is checked by the clock when access is resolved (and the cache never outlives it): no job, no sweep.
func TestTemporaryAccessEndsByTheClock(t *testing.T) {
	f := newDelegFixture(t)
	if code, _ := f.lend(t, f.lender, "grantee", f.viewerRole, 0, 2*time.Second); code != http.StatusCreated {
		t.Fatalf("lend: %d", code)
	}
	if got := f.rolesStatus(f.grantee); got != http.StatusOK {
		t.Fatalf("before the end: %d", got)
	}
	time.Sleep(2500 * time.Millisecond)
	if got := f.rolesStatus(f.grantee); got != http.StatusForbidden {
		t.Fatalf("after the end: %d", got)
	}
	rec := f.s.do(http.MethodGet, alphaHost, "/access-delegations?status=expired", f.lender, "")
	if items := decode[itemsOut[delegationRow]](t, rec).Items; len(items) != 1 {
		t.Fatalf("expired list: %+v", items)
	}
}

func TestTemporaryAccessNotYetStarted(t *testing.T) {
	f := newDelegFixture(t)
	if code, _ := f.lend(t, f.lender, "grantee", f.viewerRole, time.Hour, 2*time.Hour); code != http.StatusCreated {
		t.Fatalf("lend: %d", code)
	}
	if got := f.rolesStatus(f.grantee); got != http.StatusForbidden {
		t.Fatalf("before the start: %d", got)
	}
	rec := f.s.do(http.MethodGet, alphaHost, "/access-delegations?status=scheduled", f.lender, "")
	if items := decode[itemsOut[delegationRow]](t, rec).Items; len(items) != 1 {
		t.Fatalf("scheduled list: %+v", items)
	}
}

func TestTemporaryAccessStopsWhenGrantorLosesThePermission(t *testing.T) {
	f := newDelegFixture(t)
	f.lend(t, f.lender, "grantee", f.viewerRole, 0, time.Hour)
	if got := f.rolesStatus(f.grantee); got != http.StatusOK {
		t.Fatalf("before: %d", got)
	}
	if _, err := f.s.adm.Exec(bg, `DELETE FROM role_permissions WHERE role_id = $1::uuid AND permission_code = 'iam.roles.view'`, f.lenderRole); err != nil {
		t.Fatal(err)
	}
	time.Sleep(11 * time.Second) // the cache keeps delegated access for at most 10 seconds
	if got := f.rolesStatus(f.grantee); got != http.StatusForbidden {
		t.Fatalf("after the grantor lost it: %d", got)
	}
}

func TestTemporaryAccessCannotExceedTheGrantor(t *testing.T) {
	f := newDelegFixture(t)
	for name, role := range map[string]string{"permission the grantor lacks": f.wideRole, "wider scope than the grantor holds": f.wideS} {
		rec := f.s.do(http.MethodPost, alphaHost, "/access-delegations", f.lender, f.body("grantee", role, 0, time.Hour, "x"))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		want(t, rec, http.StatusForbidden, "cannot_grant")
	}
	if got := f.s.countWhere(t, `SELECT count(*) FROM access_delegations`); got != 0 {
		t.Fatalf("a refused grant left %d rows", got)
	}
}

// What a user holds only through a delegation cannot be lent on.
func TestTemporaryAccessCannotBePassedOn(t *testing.T) {
	f := newDelegFixture(t)
	alpha := f.s.tenant["alpha"]
	var role string
	if err := f.s.adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'relender', 'relender') RETURNING id::text`, alpha).Scan(&role); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"iam.delegations.create", "iam.roles.view"} {
		if _, err := f.s.adm.Exec(bg, `INSERT INTO role_permissions (tenant_id, role_id, permission_code) VALUES ($1, $2::uuid, $3)`, alpha, role, p); err != nil {
			t.Fatal(err)
		}
	}
	f.lend(t, f.admin, "grantee", role, 0, time.Hour)
	if got := f.rolesStatus(f.grantee); got != http.StatusOK {
		t.Fatalf("delegated: %d", got)
	}
	rec := f.s.do(http.MethodPost, alphaHost, "/access-delegations", f.grantee, f.body("plain", f.viewerRole, 0, time.Hour, "x"))
	want(t, rec, http.StatusForbidden, "cannot_grant")
}

func TestTemporaryAccessRefusals(t *testing.T) {
	f := newDelegFixture(t)
	beta := f.s.signIn(t, betaHost, "betaadmin", password)
	cases := []struct {
		name, body string
		status     int
		code       string
	}{
		{"self grant", f.body("lender", f.viewerRole, 0, time.Hour, "x"), 400, "validation_failed"},
		{"no reason", f.body("grantee", f.viewerRole, 0, time.Hour, " "), 400, "validation_failed"},
		{"ends in the past", f.body("grantee", f.viewerRole, 0, -time.Hour, "x"), 400, "validation_failed"},
		{"longer than 90 days", f.body("grantee", f.viewerRole, 0, 91*24*time.Hour, "x"), 400, "validation_failed"},
		{"user of another institute", f.body("betaadmin", f.viewerRole, 0, time.Hour, "x"), 400, "validation_failed"},
	}
	for _, c := range cases {
		want(t, f.s.do(http.MethodPost, alphaHost, "/access-delegations", f.lender, c.body), c.status, c.code)
	}
	// a role of another institute does not exist here
	var betaRole string
	if err := f.s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'admin'`, f.s.tenant["beta"]).Scan(&betaRole); err != nil {
		t.Fatal(err)
	}
	want(t, f.s.do(http.MethodPost, alphaHost, "/access-delegations", f.admin, f.body("grantee", betaRole, 0, time.Hour, "x")), 400, "validation_failed")
	// the other institute sees and revokes nothing of ours
	_, id := f.lend(t, f.lender, "grantee", f.viewerRole, 0, time.Hour)
	if items := decode[itemsOut[delegationRow]](t, f.s.do(http.MethodGet, betaHost, "/access-delegations", beta, "")).Items; len(items) != 0 {
		t.Fatalf("beta sees %d delegations", len(items))
	}
	want(t, f.s.do(http.MethodDelete, betaHost, "/access-delegations/"+id, beta, ""), http.StatusNotFound, "")
	if got := f.rolesStatus(f.grantee); got != http.StatusOK {
		t.Fatalf("grantee lost access to another institute's revoke: %d", got)
	}
}

func TestAccessDelegationPermissionMatrix(t *testing.T) {
	f := newDelegFixture(t)
	plain := f.s.signIn(t, alphaHost, "plain", password)
	manager := f.s.signIn(t, alphaHost, "manager", password) // iam.users.*, not iam.delegations.*
	_, id := f.lend(t, f.lender, "grantee", f.viewerRole, 0, time.Hour)
	for name, tok := range map[string]string{"no role": plain, "iam.users only": manager} {
		want(t, f.s.do(http.MethodGet, alphaHost, "/access-delegations", tok, ""), http.StatusForbidden, "")
		want(t, f.s.do(http.MethodPost, alphaHost, "/access-delegations", tok, f.body("grantee", f.viewerRole, 0, time.Hour, "x")), http.StatusForbidden, "")
		if got := f.s.do(http.MethodDelete, alphaHost, "/access-delegations/"+id, tok, "").Code; got != http.StatusForbidden {
			t.Fatalf("%s revoke: %d", name, got)
		}
	}
	want(t, f.s.do(http.MethodGet, alphaHost, "/access-delegations", f.admin, ""), http.StatusOK, "")
}
