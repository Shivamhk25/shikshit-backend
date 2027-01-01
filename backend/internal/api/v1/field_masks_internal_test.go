package apiv1

import (
	"context"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/addresses"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
)

// Without an access on the context the address is hidden: the mask fails closed.
func TestMaskedAddressFailsClosed(t *testing.T) {
	l2, pc := "Flat 4", "411001"
	a := addresses.Address{Line1: "12 Lake Road", Line2: &l2, Postcode: &pc, City: "Pune"}
	if got := maskedAddress(context.Background(), a); got.Line1 != "" || got.Line2 != nil || got.Postcode != nil || got.City != "Pune" {
		t.Fatalf("no access: %+v", got)
	}
	shown := context.WithValue(context.Background(), accessKey{}, authz.Access{Effective: authz.Effective{FieldMasks: map[string][]string{}}})
	if got := maskedAddress(shown, a); got.Line1 != "12 Lake Road" {
		t.Fatalf("shown: %+v", got)
	}
	hidden := context.WithValue(context.Background(), accessKey{}, authz.Access{Effective: authz.Effective{FieldMasks: map[string][]string{"stu.student_addresses": {"street_address"}}}})
	if got := maskedAddress(hidden, a); got.Line1 != "" {
		t.Fatalf("hidden: %+v", got)
	}
}
