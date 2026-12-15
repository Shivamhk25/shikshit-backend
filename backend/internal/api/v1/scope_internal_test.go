package apiv1

import (
	"context"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
)

// The roles shipped today never give a narrow scope a write permission on students, so these rules are checked here
// directly: a custom role with stu.*.* on class sections must still not write, and a scope the resource cannot apply
// must refuse the request instead of being skipped.
func TestNarrowToScope(t *testing.T) {
	students, addresses := scopedResources["stu.students"], scopedResources["stu.student_addresses"]
	cases := []struct {
		name       string
		policy     *scopePolicy
		scopes     []string
		permission string
		ok         bool
		limit      []string // nil = no limit expected
	}{
		{"institute-wide read", students, []string{"tenant", "class_section:1"}, "stu.students.view", true, nil},
		{"institute-wide write", students, []string{"tenant"}, "stu.students.create", true, nil},
		{"class-section read", students, []string{"class_section:1", "class_section:2"}, "stu.students.view", true, []string{"1", "2"}},
		{"no assignment read", students, []string{}, "stu.students.view", true, []string{}},
		{"class-section write", students, []string{"class_section:1"}, "stu.students.edit", false, nil},
		{"class-section delete", students, []string{"class_section:1"}, "stu.students.delete", false, nil},
		{"mixed with a foreign scope", students, []string{"class_section:1", "self"}, "stu.students.view", false, nil},
		{"hostel scope", students, []string{"assigned_hostel:3"}, "stu.students.view", false, nil},
		{"addresses by class section", addresses, []string{"class_section:1"}, "stu.student_addresses.view", false, nil},
		{"addresses institute-wide", addresses, []string{"tenant"}, "stu.student_addresses.view", true, nil},
	}
	for _, c := range cases {
		ctx, ok := narrowToScope(context.Background(), c.policy, c.scopes, c.permission)
		if ok != c.ok {
			t.Errorf("%s: ok = %v", c.name, ok)
			continue
		}
		got, limited := scope.ClassSections(ctx)
		if !ok {
			continue
		}
		if (c.limit != nil) != limited || len(got) != len(c.limit) {
			t.Errorf("%s: limit = %v (%v), want %v", c.name, got, limited, c.limit)
		}
	}
}

// A caller without a school-wide grant on duty assignments reads only the assignments naming them, and never writes,
// even through a custom role that grants aca.duty_assignments.* on class sections (founder, 2026-11-30).
func TestNarrowToOwnRecords(t *testing.T) {
	own := scopedResources["aca.duty_assignments"]
	signedIn := context.WithValue(context.Background(), principalKey{}, identity.Principal{UserID: "u1"})
	cases := []struct {
		name       string
		ctx        context.Context
		scopes     []string
		permission string
		ok         bool
		limit      string
	}{
		{"school-wide read", signedIn, []string{"tenant"}, "aca.duty_assignments.view", true, ""},
		{"school-wide write", signedIn, []string{"tenant"}, "aca.duty_assignments.edit", true, ""},
		{"class-section read", signedIn, []string{"class_section:1"}, "aca.duty_assignments.view", true, "u1"},
		{"no assignment read", signedIn, []string{}, "aca.duty_assignments.view", true, "u1"},
		{"class-section create", signedIn, []string{"class_section:1"}, "aca.duty_assignments.create", false, ""},
		{"class-section edit", signedIn, []string{"class_section:1"}, "aca.duty_assignments.edit", false, ""},
		{"class-section delete", signedIn, []string{"class_section:1"}, "aca.duty_assignments.delete", false, ""},
		{"no caller", context.Background(), []string{"class_section:1"}, "aca.duty_assignments.view", false, ""},
	}
	for _, c := range cases {
		ctx, ok := narrowToScope(c.ctx, own, c.scopes, c.permission)
		if ok != c.ok {
			t.Errorf("%s: ok = %v", c.name, ok)
			continue
		}
		got, limited := scope.OwnRecords(ctx)
		if ok && (got != c.limit || limited != (c.limit != "")) {
			t.Errorf("%s: limit = %q (%v), want %q", c.name, got, limited, c.limit)
		}
	}
}

// A screen offered to a class-section scope (NarrowScope) promises that the API narrows its records. That only happens
// for resources listed in scopedResources with classSections; without the entry the records are served unfiltered.
func TestEveryClassSectionScreenIsNarrowedByTheAPI(t *testing.T) {
	for _, sc := range authz.Screens {
		if sc.NarrowScope != "class_section" {
			continue
		}
		if p := scopedResources[permissionResource(sc.Permission)]; p == nil || !p.classSections {
			t.Errorf("screen %s (%s) is offered to class sections but %s is not narrowed in scopedResources", sc.ID, sc.Permission, permissionResource(sc.Permission))
		}
	}
}
