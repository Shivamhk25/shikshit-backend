package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
	"github.com/Shivamhk25/shikshit-backend/backend/migrations"
)

// Migration 000087 (founder A-35) gives the Parent role to accounts linked to a guardian before linking did it. It
// must reach every institute with a live Parent role, skip deleted and unlinked accounts, leave a grant an admin made
// alone, bump the access version of the accounts it changes, and change nothing on a second run. The down migration
// removes only grants marked 'parent_link'.
func TestMigrationGivesLinkedParentsTheParentRole(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	alpha, bravo := newTenant(t, conn, "alpha"), newTenant(t, conn, "bravo")
	provision(t, conn, alpha)
	provision(t, conn, bravo)

	linked := func(tenant, name string) string {
		u := newUser(t, conn, tenant, name)
		admin(t, conn, `UPDATE users SET person_type = 'guardian', person_id = gen_random_uuid() WHERE id = $1`, u)
		return u
	}
	live := linked(alpha, "live")
	gone := linked(alpha, "gone")
	admin(t, conn, `UPDATE users SET deleted_at = now() WHERE id = $1`, gone)
	unlinked := newUser(t, conn, alpha, "staff")
	byHand := linked(alpha, "byhand")
	admin(t, conn, `INSERT INTO user_roles (tenant_id, user_id, role_id, reason) SELECT $1, $2, id, 'set by the office' FROM roles WHERE tenant_id = $1 AND code = 'parent'`, alpha, byHand)
	student := newUser(t, conn, alpha, "pupil")
	admin(t, conn, `UPDATE users SET person_type = 'student', person_id = gen_random_uuid() WHERE id = $1`, student)
	noRole := linked(bravo, "norole")
	admin(t, conn, `UPDATE roles SET deleted_at = now() WHERE tenant_id = $1 AND code = 'parent'`, bravo)

	grant := func(user string) string {
		t.Helper()
		var reason *string
		var n int
		if err := conn.QueryRow(bg, `SELECT count(*), max(ur.reason) FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.user_id = $1 AND r.code = 'parent'`, user).Scan(&n, &reason); err != nil {
			t.Fatal(err)
		}
		switch {
		case n == 0:
			return "none"
		case n > 1:
			return "duplicate"
		case reason == nil:
			return "<null>"
		}
		return *reason
	}
	run := func(file string) {
		t.Helper()
		sql, err := migrations.FS.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(bg, string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	// the database is already migrated: put it back in its pre-000087 state
	run("000087_parent_role_for_linked_parents.down.sql")
	before := accessVersion(t, conn, live)

	run("000087_parent_role_for_linked_parents.up.sql")
	wantGrants := map[string]string{live: "parent_link", gone: "none", unlinked: "none", byHand: "set by the office", student: "none", noRole: "none"}
	for u, w := range wantGrants {
		if got := grant(u); got != w {
			t.Errorf("user %s: grant %s, want %s", u, got, w)
		}
	}
	if after := accessVersion(t, conn, live); after <= before {
		t.Errorf("the parent's access version did not move (%d -> %d)", before, after)
	}

	again := accessVersion(t, conn, live)
	run("000087_parent_role_for_linked_parents.up.sql")
	if grant(live) != "parent_link" || accessVersion(t, conn, live) != again {
		t.Error("a second run changed the grants")
	}

	run("000087_parent_role_for_linked_parents.down.sql")
	if grant(live) != "none" || grant(byHand) != "set by the office" {
		t.Errorf("down: live %s, by hand %s", grant(live), grant(byHand))
	}
}
