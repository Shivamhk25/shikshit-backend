package apiv1_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
)

// Founder A-35: linking an account to a guardian gives it the institute's Parent role, marked as made by linking, so
// a school can turn parent self-service off per role; unlinking takes back only that grant.

type parentRoleGrant struct {
	Reason    *string
	GrantedBy *string
}

// parentRoleGrants lists the user's user_roles rows for the role with code 'parent' (live or deleted).
func (s usersStack) parentRoleGrants(t *testing.T, user string) []parentRoleGrant {
	t.Helper()
	rows, err := s.adm.Query(bg, `SELECT ur.reason, ur.granted_by::text FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.user_id = $1::uuid AND r.code = 'parent'`, s.ids[user])
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []parentRoleGrant
	for rows.Next() {
		var g parentRoleGrant
		if err := rows.Scan(&g.Reason, &g.GrantedBy); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

// lastParentRoleAudit is the "parentRole" outcome of the user's latest link or unlink audit entry.
func (s usersStack) lastParentRoleAudit(t *testing.T, action, user string) string {
	t.Helper()
	var role *string
	if err := s.adm.QueryRow(bg, `SELECT after->>'parentRole' FROM audit_log WHERE action = $1 AND resource_id = $2
		ORDER BY id DESC LIMIT 1`, action, s.ids[user]).Scan(&role); err != nil {
		t.Fatalf("%s audit for %s: %v", action, user, err)
	}
	if role == nil {
		return "<none>"
	}
	return *role
}

func (s usersStack) permissions(t *testing.T, token string) []string {
	t.Helper()
	rec := s.do(http.MethodGet, alphaHost, "/me/access", token, "")
	want(t, rec, http.StatusOK, "")
	return decode[struct{ Permissions []string }](t, rec).Permissions
}

func TestLinkingAParentAccountGivesTheParentRole(t *testing.T) {
	s := newUsersStack(t)
	f := s.parentFixture(t)
	if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'slf')`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	admin := s.signIn(t, alphaHost, "admin", password)
	// signed in before the link: the access cache must not keep the old answer
	parent := s.signIn(t, alphaHost, "parent1", password)
	if slices.Contains(s.permissions(t, parent), "slf.child_switcher.view") {
		t.Fatal("an unlinked account already has self-service")
	}

	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent1"], f.guardian["sunil"])), http.StatusOK, "")
	g := s.parentRoleGrants(t, "parent1")
	if len(g) != 1 || g[0].Reason == nil || *g[0].Reason != "parent_link" || g[0].GrantedBy == nil || *g[0].GrantedBy != s.ids["admin"] {
		t.Fatalf("grants after link = %+v, want one parent_link grant by the admin", g)
	}
	if got := s.lastParentRoleAudit(t, "parent_links.link", "parent1"); got != "granted" {
		t.Errorf("link audit parentRole = %s", got)
	}
	perms := s.permissions(t, parent)
	for _, p := range []string{"slf.child_switcher.view", "slf.attendance_calendar.view"} {
		if !slices.Contains(perms, p) {
			t.Errorf("right after linking /me/access lacks %s", p)
		}
	}

	// linking again (same guardian, or another guardian) does not add a second grant
	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent1"], f.guardian["sunil"])), http.StatusOK, "")
	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent1"], f.guardian["kavya"])), http.StatusOK, "")
	if g := s.parentRoleGrants(t, "parent1"); len(g) != 1 {
		t.Fatalf("grants after relinking = %+v", g)
	}
	if got := s.lastParentRoleAudit(t, "parent_links.link", "parent1"); got != "held" {
		t.Errorf("relink audit parentRole = %s, want held", got)
	}

	// relinking the same guardian repairs a role that was taken away
	if _, err := s.adm.Exec(bg, `DELETE FROM user_roles WHERE user_id = $1::uuid`, s.ids["parent1"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent1"], f.guardian["kavya"])), http.StatusOK, "")
	if g := s.parentRoleGrants(t, "parent1"); len(g) != 1 {
		t.Fatalf("same-guardian relink did not restore the role: %+v", g)
	}

	// unlink takes the link-made grant back, and the permission goes at once
	want(t, s.do(http.MethodDelete, alphaHost, "/parent-links/"+s.ids["parent1"], admin, ""), http.StatusNoContent, "")
	if g := s.parentRoleGrants(t, "parent1"); len(g) != 0 {
		t.Fatalf("grants after unlink = %+v", g)
	}
	if got := s.lastParentRoleAudit(t, "parent_links.unlink", "parent1"); got != "removed" {
		t.Errorf("unlink audit parentRole = %s", got)
	}
	if slices.Contains(s.permissions(t, parent), "slf.child_switcher.view") {
		t.Error("after unlink /me/access still grants self-service")
	}
}

func TestUnlinkKeepsAParentRoleAnAdminAssigned(t *testing.T) {
	s := newUsersStack(t)
	f := s.parentFixture(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	var roleID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'parent'`, s.tenant["alpha"]).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPut, alphaHost, "/users/"+s.ids["parent2"]+"/roles", admin, fmt.Sprintf(`{"roleIds":[%q]}`, roleID)), http.StatusOK, "")

	want(t, s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent2"], f.guardian["kavya"])), http.StatusOK, "")
	if got := s.lastParentRoleAudit(t, "parent_links.link", "parent2"); got != "held" {
		t.Errorf("link audit parentRole = %s, want held", got)
	}
	g := s.parentRoleGrants(t, "parent2")
	if len(g) != 1 || g[0].Reason != nil {
		t.Fatalf("the hand-assigned grant must stay as it was: %+v", g)
	}
	want(t, s.do(http.MethodDelete, alphaHost, "/parent-links/"+s.ids["parent2"], admin, ""), http.StatusNoContent, "")
	if g := s.parentRoleGrants(t, "parent2"); len(g) != 1 {
		t.Fatalf("unlink removed a Parent role an admin assigned: %+v", g)
	}
	if got := s.lastParentRoleAudit(t, "parent_links.unlink", "parent2"); got != "kept" {
		t.Errorf("unlink audit parentRole = %s, want kept", got)
	}
}

func TestLinkingStillWorksWithoutAParentRole(t *testing.T) {
	s := newUsersStack(t)
	f := s.parentFixture(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	if _, err := s.adm.Exec(bg, `UPDATE roles SET deleted_at = now() WHERE tenant_id = $1 AND code = 'parent'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	rec := s.do(http.MethodPost, alphaHost, "/parent-links", admin, linkBody(s.ids["parent1"], f.guardian["sunil"]))
	want(t, rec, http.StatusOK, "")
	if acc := decode[parentAccountOut](t, rec); len(acc.Children) != 2 {
		t.Fatalf("linked account shows %d children: %s", len(acc.Children), rec.Body)
	}
	if g := s.parentRoleGrants(t, "parent1"); len(g) != 0 {
		t.Fatalf("a deleted Parent role was granted: %+v", g)
	}
	if got := s.lastParentRoleAudit(t, "parent_links.link", "parent1"); got != "missing" {
		t.Errorf("link audit parentRole = %s, want missing", got)
	}
	want(t, s.do(http.MethodDelete, alphaHost, "/parent-links/"+s.ids["parent1"], admin, ""), http.StatusNoContent, "")
}
