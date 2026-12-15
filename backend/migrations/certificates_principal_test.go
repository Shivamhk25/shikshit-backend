package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

var principalCrtGrants = []string{"crt.*.view", "crt.certificate_templates.*", "crt.print_templates.*", "crt.report_card_templates.*", "crt.report_cards.*"}

// Migration 000135 (CRT-01): the Principal only views certificates. An existing institute's unedited Principal role
// holds crt.*.* before it; the up step swaps that for the view grant plus the template and report card grants, in the
// role template too, and leaves a role that only looks like a principal alone. The same migration makes the print
// history insert-only and the number counter undeletable for the application role.
func TestCertificatesMigrationNarrowsAnExistingPrincipalAndLimitsTheAppRole(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	tenant := newTenant(t, conn, "alpha")
	provision(t, conn, tenant)
	admin(t, conn, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'vice_principal', 'Vice principal')`, tenant)
	admin(t, conn, `INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) SELECT $1, id, 'crt.*.*', 'tenant' FROM roles WHERE tenant_id = $1 AND code = 'vice_principal'`, tenant)

	// the state before the migration: the down step gives the Principal crt.*.* back, in the template and in the role
	runMigrationFile(t, d, "000135_certificates.down.sql")
	if g := grantsOf(t, d, tenant, "principal"); !g["crt.*.*"] || g["crt.*.view"] {
		t.Fatalf("before 000135 the principal holds %v, want crt.*.*", g)
	}
	if g := templateGrants(t, d, "principal"); g["crt.*.*"] != "tenant" {
		t.Fatalf("before 000135 the principal template holds %v", g)
	}

	runMigrationFile(t, d, "000135_certificates.up.sql")
	for _, got := range []map[string]bool{grantsOf(t, d, tenant, "principal"), asSet(templateGrants(t, d, "principal"))} {
		if got["crt.*.*"] {
			t.Error("the principal still holds crt.*.* after 000135")
		}
		for _, g := range principalCrtGrants {
			if !got[g] {
				t.Errorf("the principal lacks %s after 000135 (has %v)", g, got)
			}
		}
	}
	if !grantsOf(t, d, tenant, "vice_principal")["crt.*.*"] {
		t.Error("a role that only looks like a principal was changed")
	}

	// the application role: print history is insert-only, certificates and counters are never deleted, counters are upserted
	has := func(table, priv string) bool {
		return mustScan[bool](t, conn.QueryRow(bg, `SELECT has_table_privilege('shikshit_app', $1, $2)`, table, priv))
	}
	for table, want := range map[string]map[string]bool{
		"certificate_prints":   {"INSERT": true, "SELECT": true, "UPDATE": false, "DELETE": false},
		"certificate_counters": {"INSERT": true, "SELECT": true, "UPDATE": true, "DELETE": false},
		"certificates":         {"INSERT": true, "SELECT": true, "UPDATE": true, "DELETE": false},
	} {
		for priv, w := range want {
			if got := has(table, priv); got != w {
				t.Errorf("shikshit_app %s on %s = %v, want %v", priv, table, got, w)
			}
		}
	}
}
