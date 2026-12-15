package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
	"github.com/Shivamhk25/shikshit-backend/backend/migrations"
)

// Migration 000088 (founder A-35) gives the Student role to accounts linked to a student before linking did it. It
// must reach every institute with a live Student role, skip deleted and unlinked accounts and parents, leave a grant
// an admin made alone, bump the access version of the accounts it changes, and change nothing on a second run. The
// down migration removes only grants marked 'student_link' (never a parent_link grant or a hand-made one).
func TestMigrationGivesStudentAccountsTheStudentRole(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	alpha, bravo := newTenant(t, conn, "alpha"), newTenant(t, conn, "bravo")
	provision(t, conn, alpha)
	provision(t, conn, bravo)

	linked := func(tenant, name, personType string) string {
		u := newUser(t, conn, tenant, name)
		admin(t, conn, `UPDATE users SET person_type = $2, person_id = gen_random_uuid() WHERE id = $1`, u, personType)
		return u
	}
	live := linked(alpha, "live", "student")
	gone := linked(alpha, "gone", "student")
	admin(t, conn, `UPDATE users SET deleted_at = now() WHERE id = $1`, gone)
	unlinked := newUser(t, conn, alpha, "staff")
	byHand := linked(alpha, "byhand", "student")
	admin(t, conn, `INSERT INTO user_roles (tenant_id, user_id, role_id, reason) SELECT $1, $2, id, 'set by the office' FROM roles WHERE tenant_id = $1 AND code = 'student'`, alpha, byHand)
	parent := linked(alpha, "parent", "guardian")
	admin(t, conn, `INSERT INTO user_roles (tenant_id, user_id, role_id, reason) SELECT $1, $2, id, 'parent_link' FROM roles WHERE tenant_id = $1 AND code = 'parent'`, alpha, parent)
	noRole := linked(bravo, "norole", "student")
	admin(t, conn, `UPDATE roles SET deleted_at = now() WHERE tenant_id = $1 AND code = 'student'`, bravo)

	grant := func(user, role string) string {
		t.Helper()
		var reason *string
		var n int
		if err := conn.QueryRow(bg, `SELECT count(*), max(ur.reason) FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.user_id = $1 AND r.code = $2`, user, role).Scan(&n, &reason); err != nil {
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
	// the database is already migrated: put it back in its pre-000088 state
	run("000088_student_role_for_student_accounts.down.sql")
	before := accessVersion(t, conn, live)

	run("000088_student_role_for_student_accounts.up.sql")
	wantGrants := map[string]string{live: "student_link", gone: "none", unlinked: "none", byHand: "set by the office", parent: "none", noRole: "none"}
	for u, w := range wantGrants {
		if got := grant(u, "student"); got != w {
			t.Errorf("user %s: student grant %s, want %s", u, got, w)
		}
	}
	if after := accessVersion(t, conn, live); after <= before {
		t.Errorf("the student's access version did not move (%d -> %d)", before, after)
	}

	again := accessVersion(t, conn, live)
	run("000088_student_role_for_student_accounts.up.sql")
	if grant(live, "student") != "student_link" || accessVersion(t, conn, live) != again {
		t.Error("a second run changed the grants")
	}

	run("000088_student_role_for_student_accounts.down.sql")
	if grant(live, "student") != "none" || grant(byHand, "student") != "set by the office" || grant(parent, "parent") != "parent_link" {
		t.Errorf("down: live %s, by hand %s, parent %s", grant(live, "student"), grant(byHand, "student"), grant(parent, "parent"))
	}
}
