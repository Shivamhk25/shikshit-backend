package authz

import (
	"reflect"
	"testing"
)

func TestResolveFieldMasks(t *testing.T) {
	k := FieldKey("stu.student_addresses", "street_address")
	hidden := map[string][]string{"stu.student_addresses": {"street_address"}}
	for _, c := range []struct {
		name  string
		roles []RoleMasks
		want  map[string][]string
	}{
		{"no roles: restrictive default", nil, hidden},
		{"role without override takes the default", []RoleMasks{{}}, hidden},
		{"role shows it", []RoleMasks{{k: true}}, map[string][]string{}},
		{"role hides it explicitly", []RoleMasks{{k: false}}, hidden},
		{"most permissive role wins", []RoleMasks{{k: false}, {k: true}}, map[string][]string{}},
		{"a second role without override does not hide it", []RoleMasks{{k: true}, {}}, map[string][]string{}},
	} {
		if got := ResolveFieldMasks(c.roles); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEffectiveMasked(t *testing.T) {
	e := Effective{FieldMasks: map[string][]string{"stu.student_addresses": {"street_address"}}}
	if !e.Masked("stu.student_addresses", "street_address") || e.Masked("stu.student_addresses", "other") || e.Masked("stu.students", "street_address") {
		t.Fatal("Masked answers wrongly")
	}
}
