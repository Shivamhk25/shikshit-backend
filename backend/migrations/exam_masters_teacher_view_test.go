package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

// examMasterWrites are the grants founder answer A-30 (a) takes from the Teacher (migration 000090).
var examMasterWrites = []string{
	"exm.examination_types.create", "exm.examination_types.edit", "exm.examination_types.delete",
	"exm.grade_scales.create", "exm.grade_scales.edit", "exm.grade_scales.delete",
}

func checkA30(t *testing.T, when, who string, teacher map[string]bool, removed bool) {
	t.Helper()
	for _, g := range examMasterWrites {
		if teacher[g] == removed {
			t.Errorf("%s: %s teacher holds %s = %v", when, who, g, teacher[g])
		}
	}
	// the views stay, and so does managing the examinations of their own sections
	for _, g := range []string{"exm.examination_types.view", "exm.grade_scales.view", "exm.examinations.create", "exm.examinations.edit", "exm.examinations.delete"} {
		if !teacher[g] {
			t.Errorf("%s: %s teacher lost %s", when, who, g)
		}
	}
}

// Founder answer A-30 (a): teachers only view examination types and grade scales. 000090 removes the writes 000082 gave
// on class sections from the template and from existing institutes' Teacher roles, keeps a school's own school-wide
// grant, moves holders' access versions, and its down migration puts the writes back where the view is still held.
func TestTeachersOnlyViewExamMastersFollowingFounderAnswerA30(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	defer conn.Close(bg)
	tenant := newTenant(t, conn, "alpha")
	provision(t, conn, tenant)
	own := newTenant(t, conn, "beta")
	provision(t, conn, own)
	tina := newUser(t, conn, tenant, "tina")
	admin(t, conn, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND code = 'teacher'`, tenant, tina)

	tt := templateGrants(t, d, "teacher")
	checkA30(t, "after 000090", "template", asSet(tt), true)
	if tt["exm.examination_types.view"] != "class_section" {
		t.Errorf("teacher template view scope = %q", tt["exm.examination_types.view"])
	}
	checkA30(t, "after 000090", "new institute's", grantsOf(t, d, tenant, "teacher"), true)

	runMigrationFile(t, d, "000090_exam_masters_teacher_view.down.sql")
	checkA30(t, "after the down migration", "template", asSet(templateGrants(t, d, "teacher")), false)
	if s := templateGrants(t, d, "teacher")["exm.grade_scales.edit"]; s != "class_section" {
		t.Errorf("restored template scope = %q, want class_section", s)
	}
	checkA30(t, "after the down migration", "existing institute's", grantsOf(t, d, tenant, "teacher"), false)

	// beta decided its teachers manage examination types school-wide: that is the school's choice, not 000082's grant
	admin(t, conn, `UPDATE role_permissions SET scope = 'tenant' FROM roles r WHERE role_permissions.role_id = r.id AND r.tenant_id = $1
		AND r.code = 'teacher' AND role_permissions.permission_code = 'exm.examination_types.create'`, own)

	before := accessVersion(t, conn, tina)
	runMigrationFile(t, d, "000090_exam_masters_teacher_view.up.sql")
	checkA30(t, "after the up migration", "template", asSet(templateGrants(t, d, "teacher")), true)
	checkA30(t, "after the up migration", "existing institute's", grantsOf(t, d, tenant, "teacher"), true)
	if after := accessVersion(t, conn, tina); after <= before {
		t.Errorf("the teacher's access version did not move (%d -> %d)", before, after)
	}
	beta := grantsOf(t, d, own, "teacher")
	if !beta["exm.examination_types.create"] || beta["exm.examination_types.edit"] || beta["exm.grade_scales.create"] {
		t.Errorf("a school's own school-wide grant was not kept, or a class-section one stayed: %v", beta)
	}
}
