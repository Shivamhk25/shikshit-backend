package apiv1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// stubAuth accepts the token "good" as a user with no roles.
type stubAuth struct{}

func (stubAuth) Login(context.Context, string, string, identity.Client) (identity.Tokens, error) {
	return identity.Tokens{}, identity.ErrUnauthenticated
}
func (stubAuth) Refresh(context.Context, string, identity.Client) (identity.Tokens, error) {
	return identity.Tokens{}, identity.ErrUnauthenticated
}
func (stubAuth) Logout(context.Context, string) error { return nil }
func (stubAuth) Authenticate(_ context.Context, token string) (identity.Principal, error) {
	if token != "good" {
		return identity.Principal{}, identity.ErrUnauthenticated
	}
	return identity.Principal{UserID: "u1", TenantID: "t1", AccessVersion: 1}, nil
}

// stubAccess gives every user the aca module and no permissions.
type stubAccess struct{}

func (stubAccess) Resolve(context.Context, string) (authz.Access, error) {
	return authz.Access{UserID: "u1", Modules: []string{"aca"}}, nil
}

// callThrough runs the access middleware for operationID and reports the status and whether the handler ran with
// the caller's principal on the context.
func callThrough(t *testing.T, operationID, token string) (int, string, bool) {
	t.Helper()
	h := New("test", WithAuth(stubAuth{}), WithAccess(stubAccess{}))
	ran := false
	next := func(c echo.Context, _ any) (any, error) {
		_, ok := PrincipalFrom(c.Request().Context())
		ran = ok || publicOperations[operationID]
		return nil, c.NoContent(http.StatusNoContent)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	if _, err := h.authenticate(next, operationID)(c, nil); err != nil {
		t.Fatalf("%s: %v", operationID, err)
	}
	return rec.Code, rec.Body.String(), ran
}

func TestAccessMiddlewareFailsClosed(t *testing.T) {
	const unclassified = "SomeOperationNobodyClassified"
	if publicOperations[unclassified] || platformOperations[unclassified] || selfOperations[unclassified] {
		t.Fatal("test operation id is classified")
	}
	if _, ok := operationAccess[unclassified]; ok {
		t.Fatal("test operation id is classified")
	}

	code, body, ran := callThrough(t, unclassified, "good")
	if code != http.StatusForbidden || !strings.Contains(body, "permission_denied") || ran {
		t.Errorf("unclassified operation for a signed-in user = %d %s (handler ran: %v), want 403 permission_denied", code, body, ran)
	}
	if code, _, ran := callThrough(t, unclassified, ""); code != http.StatusUnauthorized || ran {
		t.Errorf("unclassified operation without a token = %d (handler ran: %v), want 401", code, ran)
	}

	// a self operation still works for a user with no roles, with the principal set
	if code, body, ran := callThrough(t, "GetMyPreferences", "good"); code != http.StatusNoContent || !ran {
		t.Errorf("self operation = %d %s (handler ran with principal: %v)", code, body, ran)
	}
	// a permissioned operation still needs its permission
	if code, body, ran := callThrough(t, "ListRooms", "good"); code != http.StatusForbidden || !strings.Contains(body, "permission_denied") || ran {
		t.Errorf("permissioned operation without the permission = %d %s (handler ran: %v)", code, body, ran)
	}
	// a public operation needs no token
	if code, body, ran := callThrough(t, "Login", ""); code != http.StatusNoContent || !ran {
		t.Errorf("public operation without a token = %d %s (handler ran: %v)", code, body, ran)
	}
}
