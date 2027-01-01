package authz

import "sort"

// MaskableField is a sensitive field an institute can hide from, or show to, the holders of a role (IAM-07).
//
// Only fields the API really withholds are listed. Adding a field here without enforcing it in the serializer would
// show a toggle that does nothing, so each entry names where it is enforced.
type MaskableField struct {
	Resource string // permission resource the field belongs to, e.g. "stu.student_addresses"
	Field    string // the name of the field group, e.g. "street_address"
	Label    string
	// DefaultVisible is what a role without an override gets. Restrictive defaults are false.
	DefaultVisible bool
}

// FieldCatalog lists every maskable field.
//
//   - stu.student_addresses / street_address: line1, line2 and postcode of a student's address (enforced in
//     internal/api/v1/field_masks.go). Hidden by default for every role, Admin included, until the founder answers
//     who may see a child's home address (open question P-5). City, state and country stay visible.
var FieldCatalog = []MaskableField{
	{Resource: "stu.student_addresses", Field: "street_address", Label: "Street address and postcode of a student's address", DefaultVisible: false},
}

// FindField returns the catalogue entry, if the pair exists.
func FindField(resource, field string) (MaskableField, bool) {
	for _, f := range FieldCatalog {
		if f.Resource == resource && f.Field == field {
			return f, true
		}
	}
	return MaskableField{}, false
}

// RoleMasks is one role's overrides, keyed by FieldKey: true shows the field, false hides it.
type RoleMasks map[string]bool

// FieldKey joins resource and field into the key RoleMasks uses.
func FieldKey(resource, field string) string { return resource + "/" + field }

// ResolveFieldMasks returns, per resource, the fields the user must not see. A role without an override takes the
// field's default; across roles the most permissive wins (as for scopes). A user with no active role gets defaults.
func ResolveFieldMasks(roles []RoleMasks) map[string][]string {
	out := map[string][]string{}
	for _, f := range FieldCatalog {
		visible := len(roles) == 0 && f.DefaultVisible
		for _, r := range roles {
			v, ok := r[FieldKey(f.Resource, f.Field)]
			if !ok {
				v = f.DefaultVisible
			}
			visible = visible || v
		}
		if !visible {
			out[f.Resource] = append(out[f.Resource], f.Field)
		}
	}
	for _, fields := range out {
		sort.Strings(fields)
	}
	return out
}

// Masked reports whether the field is hidden from this user.
func (e Effective) Masked(resource, field string) bool {
	for _, f := range e.FieldMasks[resource] {
		if f == field {
			return true
		}
	}
	return false
}
