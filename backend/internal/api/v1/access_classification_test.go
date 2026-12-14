package apiv1_test

import (
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	apiv1 "github.com/Shivamhk25/shikshit-backend/backend/internal/api/v1"
)

// goAccessClasses is every Go access set by operation name: public, platform, permissioned and self.
func goAccessClasses() map[string]map[string]bool {
	perm := map[string]bool{}
	for k := range apiv1.OperationAccess() {
		perm[k] = true
	}
	return map[string]map[string]bool{
		"x-public":        apiv1.PublicOperations(),
		"x-platform":      apiv1.PlatformOperations(),
		"x-permission":    perm,
		"x-authenticated": apiv1.SelfOperations(),
	}
}

// Every operation in the contract declares exactly one access rule, and the middleware's sets are exactly the spec's.
// The middleware refuses an operation in no set (fail closed), so a missing entry shows up here, not in production.
func TestEveryContractOperationHasExactlyOneAccessRule(t *testing.T) {
	raw, err := os.ReadFile("../../../api/openapi/openapi.bundled.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]bool{"x-public": {}, "x-platform": {}, "x-permission": {}, "x-authenticated": {}}
	seen := 0
	for path, methods := range spec.Paths {
		for method, raw := range methods {
			op, ok := raw.(map[string]any) // path items also hold shared "parameters", which is not an operation
			if !ok {
				continue
			}
			id, _ := op["operationId"].(string)
			if id == "" {
				continue
			}
			seen++
			name := strings.ToUpper(id[:1]) + id[1:]
			var marks []string
			for _, m := range []string{"x-public", "x-platform", "x-authenticated"} {
				if v, _ := op[m].(bool); v {
					marks = append(marks, m)
				}
			}
			if v, _ := op["x-permission"].(string); v != "" {
				marks = append(marks, "x-permission")
			}
			if len(marks) != 1 {
				t.Errorf("%s %s (%s) must declare exactly one of x-public, x-platform, x-permission, x-authenticated; has %v", strings.ToUpper(method), path, name, marks)
				continue
			}
			want[marks[0]][name] = true
		}
	}
	if seen < 4 {
		t.Fatalf("only %d operations found in the contract", seen)
	}
	for class, got := range goAccessClasses() {
		for name := range want[class] {
			if !got[name] {
				t.Errorf("%s is %s in the contract but not in the middleware's set", name, class)
			}
		}
		for name := range got {
			if !want[class][name] {
				t.Errorf("%s is in the middleware's %s set but the contract does not mark it so", name, class)
			}
		}
	}
}

// Every operation the generated server can route is in exactly one Go access set. A new operation without an access
// rule fails here (and would be refused with 403 by the middleware).
func TestEveryGeneratedOperationIsClassified(t *testing.T) {
	classes := goAccessClasses()
	iface := reflect.TypeOf((*gen.StrictServerInterface)(nil)).Elem()
	if iface.NumMethod() < 4 {
		t.Fatalf("only %d generated operations", iface.NumMethod())
	}
	generated := map[string]bool{}
	for i := 0; i < iface.NumMethod(); i++ {
		name := iface.Method(i).Name
		generated[name] = true
		var in []string
		for class, set := range classes {
			if set[name] {
				in = append(in, class)
			}
		}
		sort.Strings(in)
		if len(in) != 1 {
			t.Errorf("generated operation %s must be in exactly one access set; is in %v", name, in)
		}
	}
	for class, set := range classes {
		for name := range set {
			if !generated[name] {
				t.Errorf("%s set lists %s, which is not a generated operation", class, name)
			}
		}
	}
}

// End to end on the real stack: a user with no roles may call a self operation, is refused a permissioned one, and a
// public operation needs no token.
func TestSelfPermissionedAndPublicOperationsThroughTheStack(t *testing.T) {
	s := newAccessStack(t)
	nobody := s.signIn(t, "nobody").AccessToken
	if rec := s.get("/me/access", nobody); rec.Code != http.StatusOK {
		t.Errorf("self operation for a user with no roles = %d %s", rec.Code, rec.Body)
	}
	rec := s.get("/rooms", nobody)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "permission_denied") {
		t.Errorf("permissioned operation without the permission = %d %s", rec.Code, rec.Body)
	}
	if rec := s.get("/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("public operation without a token = %d %s", rec.Code, rec.Body)
	}
	if rec := s.get("/me/access", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("self operation without a token = %d", rec.Code)
	}
}
