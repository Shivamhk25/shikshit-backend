package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

// EXM-04: the Teacher holds no grant on entrance exam results; the Registrar views and enters results (create) but does
// not publish or correct (edit, delete). The down migration gives the Teacher the class-section grants back.
func TestEntranceExamResultGrants(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	tenant := newTenant(t, conn, "alpha")
	provision(t, conn, tenant)
	has := func(g map[string]string, code string) bool { _, ok := g[code]; return ok }
	check := func(when string) {
		t.Helper()
		teacher, registrar := templateGrants(t, d, "teacher"), templateGrants(t, d, "registrar")
		for _, a := range []string{"view", "create", "edit", "delete"} {
			code := "exm.entrance_exam_results." + a
			if has(teacher, code) {
				t.Errorf("%s: teacher template holds %s = %v", when, code, has(teacher, code))
			}
			if mine := grantsOf(t, d, tenant, "teacher"); mine[code] {
				t.Errorf("%s: teacher role holds %s = %v", when, code, mine[code])
			}
		}
		reg := grantsOf(t, d, tenant, "registrar")
		if registrar["exm.entrance_exam_results.create"] != "tenant" || !reg["exm.entrance_exam_results.create"] {
			t.Errorf("%s: registrar cannot create results (template %q)", when, registrar["exm.entrance_exam_results.create"])
		}
		for _, a := range []string{"edit", "delete"} {
			if has(registrar, "exm.entrance_exam_results."+a) || reg["exm.entrance_exam_results."+a] {
				t.Errorf("%s: registrar holds results %s", when, a)
			}
		}
	}
	check("after 000135")
	runMigrationFile(t, d, "000135_entrance_exam_results.down.sql")
	for _, a := range []string{"view", "create", "edit", "delete"} {
		if s := templateGrants(t, d, "teacher")["exm.entrance_exam_results."+a]; s != "class_section" {
			t.Errorf("down: teacher template %s scope = %q, want class_section", a, s)
		}
	}
}
