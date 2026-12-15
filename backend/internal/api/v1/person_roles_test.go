package apiv1_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
)

// Founder A-35: the role follows the person link on the Users screen too. Creating or editing a user with
// personType guardian gives the Parent role, with student the Student role, marked as made by the link; changing the
// link's type takes back only that marked grant; a role an admin assigned by hand stays; a missing role still saves.

// roleGrants lists the user's user_roles rows as "<role code>:<reason or <null>>", sorted.
func (s usersStack) roleGrants(t *testing.T, userID string) []string {
	t.Helper()
	rows, err := s.adm.Query(bg, `SELECT r.code || ':' || COALESCE(ur.reason, '<null>') FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.user_id = $1::uuid ORDER BY 1`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

// lastPersonRoleAudit is after.personRole of the user's latest users.create or users.update entry ("<none>" if absent).
func (s usersStack) lastPersonRoleAudit(t *testing.T, action, userID string) string {
	t.Helper()
	var role *string
	if err := s.adm.QueryRow(bg, `SELECT (after->'personRole')::text FROM audit_log WHERE action = $1 AND resource_id = $2
		ORDER BY id DESC LIMIT 1`, action, userID).Scan(&role); err != nil {
		t.Fatalf("%s audit for %s: %v", action, userID, err)
	}
	if role == nil {
		return "<none>"
	}
	return *role
}

func (s usersStack) accessVersionOf(t *testing.T, userID string) int64 {
	t.Helper()
	var v int64
	if err := s.adm.QueryRow(bg, `SELECT access_version FROM users WHERE id = $1::uuid`, userID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUserPersonLinkGivesAndTakesTheRole(t *testing.T) {
	s := newUsersStack(t)
	f := s.parentFixture(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	eq := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: grants %v, want %v", what, got, want)
		}
	}

	// create as a guardian's account: the Parent role, granted by the admin
	rec := s.do(http.MethodPost, alphaHost, "/users", admin, fmt.Sprintf(`{"username":"sunil.p","displayName":"Sunil","personType":"guardian","personId":%q}`, f.guardian["sunil"]))
	want(t, rec, http.StatusCreated, "")
	id := decode[userOut](t, rec).ID
	eq("create guardian", s.roleGrants(t, id), "parent:parent_link")
	var by *string
	if err := s.adm.QueryRow(bg, `SELECT granted_by::text FROM user_roles WHERE user_id = $1::uuid`, id).Scan(&by); err != nil || by == nil || *by != s.ids["admin"] {
		t.Errorf("granted_by = %v, %v; want the admin", by, err)
	}
	if got := s.lastPersonRoleAudit(t, "users.create", id); got != `{"role": "parent", "granted": "granted"}` {
		t.Errorf("create audit personRole = %s", got)
	}

	// another guardian: same role, one grant
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, fmt.Sprintf(`{"personType":"guardian","personId":%q}`, f.guardian["kavya"])), http.StatusOK, "")
	eq("other guardian", s.roleGrants(t, id), "parent:parent_link")

	// the link becomes a student: the parent grant goes, the student grant comes, and the access version moves
	v := s.accessVersionOf(t, id)
	rec = s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, fmt.Sprintf(`{"personType":"student","personId":%q}`, f.student["asha"]))
	want(t, rec, http.StatusOK, "")
	eq("to student", s.roleGrants(t, id), "student:student_link")
	if got := decode[struct{ AccessVersion int64 }](t, rec).AccessVersion; got <= v || got != s.accessVersionOf(t, id) {
		t.Errorf("access version %d -> %d (database %d)", v, got, s.accessVersionOf(t, id))
	}
	if got := s.lastPersonRoleAudit(t, "users.update", id); got != `{"role": "student", "granted": "granted", "removed": "removed"}` {
		t.Errorf("update audit personRole = %s", got)
	}

	// a name change leaves the roles and adds no personRole to the audit
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, `{"displayName":"Asha's account"}`), http.StatusOK, "")
	eq("rename", s.roleGrants(t, id), "student:student_link")
	if got := s.lastPersonRoleAudit(t, "users.update", id); got != "<none>" {
		t.Errorf("rename audit personRole = %s", got)
	}

	// back to a guardian: only the student_link grant is removed
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, fmt.Sprintf(`{"personType":"guardian","personId":%q}`, f.guardian["sunil"])), http.StatusOK, "")
	eq("back to guardian", s.roleGrants(t, id), "parent:parent_link")
}

func TestUserPersonLinkKeepsAHandAssignedRole(t *testing.T) {
	s := newUsersStack(t)
	f := s.parentFixture(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	var roleID string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'student'`, s.tenant["alpha"]).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	id := s.ids["parent1"]
	want(t, s.do(http.MethodPut, alphaHost, "/users/"+id+"/roles", admin, fmt.Sprintf(`{"roleIds":[%q]}`, roleID)), http.StatusOK, "")

	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, fmt.Sprintf(`{"personType":"student","personId":%q}`, f.student["asha"])), http.StatusOK, "")
	if got := s.roleGrants(t, id); !slices.Equal(got, []string{"student:<null>"}) {
		t.Fatalf("the hand-assigned grant must stay as it was: %v", got)
	}
	if got := s.lastPersonRoleAudit(t, "users.update", id); got != `{"role": "student", "granted": "held"}` {
		t.Errorf("audit personRole = %s, want held", got)
	}
	// leaving the student link does not take away a Student role the admin gave
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, fmt.Sprintf(`{"personType":"guardian","personId":%q}`, f.guardian["kavya"])), http.StatusOK, "")
	if got := s.roleGrants(t, id); !slices.Equal(got, []string{"parent:parent_link", "student:<null>"}) {
		t.Fatalf("grants after the change = %v", got)
	}
	if got := s.lastPersonRoleAudit(t, "users.update", id); got != `{"role": "parent", "granted": "granted", "removed": "kept"}` {
		t.Errorf("audit personRole = %s, want kept", got)
	}
}

func TestUserPersonLinkSavesWithoutARole(t *testing.T) {
	s := newUsersStack(t)
	f := s.parentFixture(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	if _, err := s.adm.Exec(bg, `UPDATE roles SET deleted_at = now() WHERE tenant_id = $1 AND code = 'student'`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	rec := s.do(http.MethodPost, alphaHost, "/users", admin, fmt.Sprintf(`{"username":"asha.s","displayName":"Asha","personType":"student","personId":%q}`, f.student["asha"]))
	want(t, rec, http.StatusCreated, "")
	id := decode[userOut](t, rec).ID
	if got := s.roleGrants(t, id); len(got) != 0 {
		t.Fatalf("a deleted Student role was granted: %v", got)
	}
	if got := s.lastPersonRoleAudit(t, "users.create", id); got != `{"role": "student", "granted": "missing"}` {
		t.Errorf("audit personRole = %s, want missing", got)
	}
	// a user with no person link gets no role and no personRole in the audit
	rec = s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"office1","displayName":"Office"}`)
	want(t, rec, http.StatusCreated, "")
	plain := decode[userOut](t, rec).ID
	if got := s.roleGrants(t, plain); len(got) != 0 || s.lastPersonRoleAudit(t, "users.create", plain) != "<none>" {
		t.Errorf("an unlinked user: grants %v, audit %s", got, s.lastPersonRoleAudit(t, "users.create", plain))
	}
}
