package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
	"github.com/Shivamhk25/shikshit-backend/backend/migrations"
)

// entranceWrites are the grants founder answer A-34 (a) moves from the Teacher to the Registrar (migration 000082).
var entranceWrites = []string{
	"exm.entrance_exams.create", "exm.entrance_exams.edit", "exm.entrance_exams.delete",
	"exm.entrance_exam_mapping.create", "exm.entrance_exam_mapping.edit", "exm.entrance_exam_mapping.delete",
}

func runMigrationFile(t *testing.T, d *dbtest.DB, name string) {
	t.Helper()
	sql, err := migrations.FS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	conn := d.Admin(t)
	defer conn.Close(bg)
	if _, err := conn.Exec(bg, string(sql)); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// templateGrants is what a role template grants, with the scope of each grant.
func templateGrants(t *testing.T, d *dbtest.DB, template string) map[string]string {
	t.Helper()
	conn := d.Admin(t)
	defer conn.Close(bg)
	rows, err := conn.Query(bg, `SELECT permission_code, scope FROM role_template_permissions WHERE template_code = $1`, template)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var c, s string
		if err := rows.Scan(&c, &s); err != nil {
			t.Fatal(err)
		}
		out[c] = s
	}
	return out
}

// checkA34 says whether a set of grants is the one after 000082 (narrowed) or before it.
func checkA34(t *testing.T, when, who string, teacher, registrar map[string]bool, narrowed bool) {
	t.Helper()
	if teacher["exm.*.*"] == narrowed {
		t.Errorf("%s: %s teacher holds exm.*.* = %v", when, who, teacher["exm.*.*"])
	}
	for _, g := range entranceWrites {
		if teacher[g] {
			t.Errorf("%s: %s teacher holds %s", when, who, g)
		}
		if registrar[g] != narrowed {
			t.Errorf("%s: %s registrar holds %s = %v", when, who, g, registrar[g])
		}
	}
	for _, g := range []string{"exm.entrance_exams.view", "exm.entrance_exam_mapping.view", "exm.examinations.create", "exm.marks_collection.edit"} {
		if teacher[g] != narrowed {
			t.Errorf("%s: %s teacher holds %s = %v", when, who, g, teacher[g])
		}
	}
	if !registrar["exm.*.view"] {
		t.Errorf("%s: %s registrar lost exm.*.view", when, who)
	}
}

func asSet(m map[string]string) map[string]bool {
	out := map[string]bool{}
	for k := range m {
		out[k] = true
	}
	return out
}

// Founder answer A-34 (a): the Principal and the Registrar manage entrance exams and their class mapping, teachers only
// view them; every other exm grant of the Teacher stays, on class sections. The down migration restores the previous
// grants (without widening a school's own narrower edit of the Teacher role), and the up migration applies to
// existing institutes' roles again and moves holders' access versions.
func TestEntranceExamGrantsFollowFounderAnswerA34(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	tenant := newTenant(t, conn, "alpha")
	provision(t, conn, tenant)
	edited := newTenant(t, conn, "beta")
	provision(t, conn, edited)
	tina := newUser(t, conn, tenant, "tina")
	admin(t, conn, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = 'teacher'`, tenant, tina)

	tt, rt := templateGrants(t, d, "teacher"), templateGrants(t, d, "registrar")
	checkA34(t, "after 000082", "template", asSet(tt), asSet(rt), true)
	for _, g := range []string{"exm.entrance_exams.view", "exm.examinations.create"} {
		if tt[g] != "class_section" {
			t.Errorf("teacher template %s scope = %q, want class_section", g, tt[g])
		}
	}
	for _, g := range entranceWrites {
		if rt[g] != "tenant" {
			t.Errorf("registrar template %s scope = %q, want tenant", g, rt[g])
		}
	}
	checkA34(t, "after 000082", "new institute's", grantsOf(t, d, tenant, "teacher"), grantsOf(t, d, tenant, "registrar"), true)

	// a school narrowed its own Teacher role further: the down migration must not widen it back to exm.*.*
	admin(t, conn, `DELETE FROM role_permissions USING roles r WHERE role_permissions.role_id = r.id AND r.tenant_id = $1
		AND r.code = 'teacher' AND role_permissions.permission_code = 'exm.marks_collection.edit'`, edited)

	// later migrations that change the same grants are undone first, in reverse order, as a real rollback would
	runMigrationFile(t, d, "000135_entrance_exam_results.down.sql")
	runMigrationFile(t, d, "000133_exam_masters_teacher_view.down.sql")
	runMigrationFile(t, d, "000122_entrance_exam_founder_answers.down.sql")
	checkA34(t, "after the down migration", "template", asSet(templateGrants(t, d, "teacher")), asSet(templateGrants(t, d, "registrar")), false)
	if s := templateGrants(t, d, "teacher")["exm.*.*"]; s != "class_section" {
		t.Errorf("restored teacher template scope = %q, want class_section", s)
	}
	teacher := grantsOf(t, d, tenant, "teacher")
	checkA34(t, "after the down migration", "existing institute's", teacher, grantsOf(t, d, tenant, "registrar"), false)
	for g := range teacher {
		if len(g) > 4 && g[:4] == "exm." && g != "exm.*.*" {
			t.Errorf("after the down migration the teacher still holds %s", g)
		}
	}
	if beta := grantsOf(t, d, edited, "teacher"); beta["exm.*.*"] || !beta["exm.entrance_exams.view"] || beta["exm.marks_collection.edit"] {
		t.Errorf("the down migration changed a school's own narrower Teacher role: %v", beta)
	}

	before := accessVersion(t, conn, tina)
	runMigrationFile(t, d, "000122_entrance_exam_founder_answers.up.sql")
	runMigrationFile(t, d, "000133_exam_masters_teacher_view.up.sql")
	runMigrationFile(t, d, "000135_entrance_exam_results.up.sql")
	checkA34(t, "after the up migration", "template", asSet(templateGrants(t, d, "teacher")), asSet(templateGrants(t, d, "registrar")), true)
	checkA34(t, "after the up migration", "existing institute's", grantsOf(t, d, tenant, "teacher"), grantsOf(t, d, tenant, "registrar"), true)
	if after := accessVersion(t, conn, tina); after <= before {
		t.Errorf("the teacher's access version did not move (%d -> %d)", before, after)
	}
}
