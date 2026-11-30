package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
	"github.com/Shivamhk25/shikshit-backend/backend/migrations"
)

// A-37 (a): migration 000095 gives the Accountant crt.print_templates.* (school-wide) on the template, so a new
// institute's Accountant has it, and on existing institutes' copies of the Accountant role; a role of the school's own
// is left alone, certificate templates stay out of reach, a re-run changes nothing, and the down file takes it back.
func TestTheAccountantManagesPrintTemplates(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	const grant = "crt.print_templates.*"

	fresh := newTenant(t, conn, "fresh")
	provision(t, conn, fresh)
	if got := grantsOf(t, d, fresh, "accountant"); !got[grant] || got["crt.certificate_templates.*"] || got["crt.*.*"] {
		t.Errorf("new institute's accountant grants = %v", got)
	}

	// an institute provisioned before 000095: its Accountant copy lacks the grant; "fee_desk" is the school's own role
	old := newTenant(t, conn, "old")
	provision(t, conn, old)
	admin(t, conn, `DELETE FROM role_permissions rp USING roles r WHERE rp.role_id = r.id AND r.tenant_id = $1 AND rp.permission_code = $2`, old, grant)
	admin(t, conn, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'fee_desk', 'Fee desk')`, old)
	user := newUser(t, conn, old, "acct")
	admin(t, conn, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = 'accountant'`, old, user)
	before := accessVersion(t, conn, user)

	up, err := migrations.FS.ReadFile("000095_print_templates_accountant.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := migrations.FS.ReadFile("000095_print_templates_accountant.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	admin(t, conn, string(up))
	if !grantsOf(t, d, old, "accountant")[grant] {
		t.Error("existing accountant role lacks the print templates grant")
	}
	if len(grantsOf(t, d, old, "fee_desk")) != 0 {
		t.Error("a school's own role was granted")
	}
	for _, role := range []string{"teacher", "librarian", "registrar"} {
		if grantsOf(t, d, old, role)[grant] {
			t.Errorf("%s gained %s", role, grant)
		}
	}
	if after := accessVersion(t, conn, user); after <= before {
		t.Errorf("the accountant's access version did not move (%d -> %d)", before, after)
	}
	n, again := len(grantsOf(t, d, old, "accountant")), accessVersion(t, conn, user)
	admin(t, conn, string(up))
	if len(grantsOf(t, d, old, "accountant")) != n || accessVersion(t, conn, user) != again {
		t.Error("running the migration twice changed something")
	}

	admin(t, conn, string(down))
	if grantsOf(t, d, old, "accountant")[grant] || grantsOf(t, d, fresh, "accountant")[grant] {
		t.Error("the down migration left the grant on a role")
	}
	if c := mustScan[int](t, conn.QueryRow(bg, `SELECT count(*) FROM role_template_permissions WHERE template_code = 'accountant' AND permission_code = $1`, grant)); c != 0 {
		t.Error("the down migration left the template grant")
	}
	admin(t, conn, string(up))
}
