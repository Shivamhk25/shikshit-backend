package apiv1_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	apiv1 "github.com/Shivamhk25/shikshit-backend/backend/internal/api/v1"
	acaelectives "github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/electives"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/subjectclasses"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/appearance"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/fieldmasks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/parentlinks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/roles"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/users"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/onb/controltower"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/sad/institutes"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/sad/platformusers"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/leave"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	stfprofile "github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stf/profile"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/addresses"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/alumni"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/conduct"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/electivechanges"
	studentelectives "github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/electives"
	stuidentity "github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/pauses"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/students"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/transfers"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/colleagues"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/files"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/messaging"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

// usersStack is the real HTTP stack (host tenancy, sign-in, access engine, users service) over an embedded
// Postgres with two institutes. In alpha: "admin" (Admin role), "manager" (may manage users but is not an Admin)
// and "plain" (no roles). In beta: "betaadmin".
type usersStack struct {
	e      *echo.Echo
	adm    *pgx.Conn
	ids    map[string]string // username -> user id
	tenant map[string]string // code -> tenant id
	store  *fakeStore        // object storage stand-in (files)
	mail   *messaging.Outbox // email queue (FND-19); links use the test base domain
	app    *pgxpool.Pool     // runtime-role pool (row-level security applies)
	appr   *approvalsFixture // approval engine with test workflow types (FND-20)
}

const (
	alphaHost = "alpha.shikshit.test"
	betaHost  = "beta.shikshit.test"
)

func newUsersStack(t *testing.T) usersStack { return newUsersStackMFA(t, false) }

// newUsersStackMFA is the same stack with two-step sign-in configured; requireForAdmins makes Admins set it up.
func newUsersStackMFA(t *testing.T, requireForAdmins bool) usersStack {
	t.Helper()
	d := dbtest.New(t)
	adm := d.Admin(t)
	t.Cleanup(func() { _ = adm.Close(bg) })
	s := usersStack{adm: adm, ids: map[string]string{}, tenant: map[string]string{}, store: newFakeStore()}

	hash, err := identity.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := adm.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	addUser := func(tenantID, username string) string {
		t.Helper()
		var id string
		if err := adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash)
			VALUES ($1, $2::text, $2::text, 'active', $3) RETURNING id::text`, tenantID, username, hash).Scan(&id); err != nil {
			t.Fatal(err)
		}
		s.ids[username] = id
		return id
	}
	resolver := tenantsByCode{}
	for _, code := range []string{"alpha", "beta"} {
		var id string
		if err := adm.QueryRow(bg, `INSERT INTO tenants (code, name) VALUES ($1::text, $1::text) RETURNING id::text`, code).Scan(&id); err != nil {
			t.Fatal(err)
		}
		tx, err := adm.Begin(bg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(bg, `SELECT set_config('app.actor_tier', 'platform', true)`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(bg, `SELECT provision_tenant_roles($1::uuid)`, id); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(bg); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'iam'), ($1, 'stu')`, id)
		s.tenant[code] = id
		resolver[code] = tenancy.Tenant{ID: id, Code: code, Name: code, Status: "live"}
	}
	alpha, beta := s.tenant["alpha"], s.tenant["beta"]
	s.grantAdmin(t, addUser(alpha, "admin"))
	s.grantAdmin(t, addUser(beta, "betaadmin"))
	addUser(alpha, "plain")
	manager := addUser(alpha, "manager")
	var roleID string
	if err := adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'user_manager', 'User manager') RETURNING id::text`, alpha).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"iam.users.view", "iam.users.create", "iam.users.edit"} {
		exec(`INSERT INTO role_permissions (tenant_id, role_id, permission_code) VALUES ($1, $2::uuid, $3)`, alpha, roleID, p)
	}
	exec(`INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2::uuid, $3::uuid)`, alpha, manager, roleID)

	// "rolemgr" may manage roles and users, and sees students only in one assigned class section.
	rolemgr := addUser(alpha, "rolemgr")
	var mgrRole string
	if err := adm.QueryRow(bg, `INSERT INTO roles (tenant_id, code, name) VALUES ($1, 'role_manager', 'Role manager') RETURNING id::text`, alpha).Scan(&mgrRole); err != nil {
		t.Fatal(err)
	}
	for _, g := range []struct{ code, scope string }{{"iam.roles.view", "tenant"}, {"iam.roles.create", "tenant"}, {"iam.roles.edit", "tenant"}, {"iam.roles.delete", "tenant"}, {"iam.users.view", "tenant"}, {"iam.users.edit", "tenant"}, {"stu.students.view", "class_section"}} {
		exec(`INSERT INTO role_permissions (tenant_id, role_id, permission_code, scope) VALUES ($1, $2::uuid, $3, $4)`, alpha, mgrRole, g.code, g.scope)
	}
	exec(`INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2::uuid, $3::uuid)`, alpha, rolemgr, mgrRole)
	exec(`INSERT INTO scope_assignments (tenant_id, user_id, scope_type, scope_ref) VALUES ($1, $2::uuid, 'class_section', 'cs-1')`, alpha, rolemgr)

	cfg, err := pgxpool.ParseConfig(d.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(bg, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s.app = pool
	s.appr = newApprovalsFixture(pool)
	if s.mail, err = messaging.NewOutbox([]byte(strings.Repeat("m", 32)), messaging.Links{BaseDomain: "shikshit.test"}); err != nil {
		t.Fatal(err)
	}
	signer, _ := identity.NewSigner([]byte(strings.Repeat("k", 32)), "shikshit", 15*time.Minute)
	auth, err := identity.NewService(pool, signer, identity.DefaultPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.ConfigureMFA([]byte(strings.Repeat("m", 32)), requireForAdmins); err != nil {
		t.Fatal(err)
	}
	s.e = echo.New()
	s.e.HTTPErrorHandler = apiv1.ErrorHandler
	s.e.Use(tenancy.Middleware(tenancy.MiddlewareConfig{Config: tenancy.Config{BaseDomains: []string{"shikshit.test"}}, Resolver: resolver,
		Skip: func(c echo.Context) bool { return apiv1.PlatformPath(c.Request().URL.Path) }}))
	platformSvc, err := identity.NewPlatformService(pool, signer, identity.DefaultPolicy, []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	apiv1.Register(s.e, apiv1.New("test", apiv1.WithAuth(auth), apiv1.WithAccess(&authz.Cache{Next: authz.Service{DB: pool}}),
		apiv1.WithUsers(users.Service{DB: pool, Mail: s.mail}), apiv1.WithRoles(roles.Service{DB: pool}), apiv1.WithFieldMasks(fieldmasks.Service{DB: pool}), apiv1.WithParentLinks(parentlinks.Service{DB: pool}), apiv1.WithSelfService(selfservice.Service{DB: pool}), apiv1.WithMyDiary(selfservice.Service{DB: pool}), apiv1.WithStaffProfiles(stfprofile.Service{DB: pool}), apiv1.WithLeaveRequests(leave.Service{DB: pool, Approvals: s.appr.svc}), apiv1.WithAppearance(appearance.Service{DB: pool}), apiv1.WithNotifications(notify.Service{DB: pool}), apiv1.WithColleagues(colleagues.Service{DB: pool}), apiv1.WithApprovals(s.appr.svc), apiv1.WithPlatform(platformSvc, apiv1.CookieConfig{Name: "shikshit_prt"}), apiv1.WithInstitutes(institutes.Service{DB: pool, Mail: s.mail}), apiv1.WithPlatformUsers(platformusers.Service{DB: pool, Mail: s.mail}), apiv1.WithFiles(files.Service{DB: pool, Store: s.store}), apiv1.WithStudents(students.Service{DB: pool}), apiv1.WithStudentIdentity(stuidentity.Service{DB: pool}), apiv1.WithStudentConductRecords(conduct.Service{DB: pool}), apiv1.WithStudentAddresses(addresses.Service{DB: pool}),
		apiv1.WithStudentTransfers(transfers.Service{DB: pool, Approvals: s.appr.svc}),
		apiv1.WithStudentPauses(pauses.Service{DB: pool}), apiv1.WithAlumni(alumni.Service{DB: pool}),
		apiv1.WithControlTower(controltower.Service{DB: pool}), apiv1.WithGoLive(controltower.Service{DB: pool}),
		apiv1.WithSubjectClassMappings(subjectclasses.Service{DB: pool}), apiv1.WithElectiveGroups(acaelectives.Service{DB: pool}),
		apiv1.WithStudentElectives(studentelectives.Service{DB: pool}), apiv1.WithStudentElectiveChanges(electivechanges.Service{DB: pool, Approvals: s.appr.svc})))
	return s
}

func (s usersStack) grantAdmin(t *testing.T, userID string) {
	t.Helper()
	if _, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id)
		SELECT u.tenant_id, u.id, r.id FROM users u JOIN roles r ON r.tenant_id = u.tenant_id AND r.code = 'admin'
		WHERE u.id = $1::uuid`, userID); err != nil {
		t.Fatal(err)
	}
}

func (s usersStack) do(method, host, path, token, body string) *httptest.ResponseRecorder {
	var r *strings.Reader
	if body != "" {
		r = strings.NewReader(body)
	} else {
		r = strings.NewReader("")
	}
	req := httptest.NewRequest(method, apiv1.BasePath+path, r)
	req.Host = host
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.e.ServeHTTP(rec, req)
	return rec
}

func (s usersStack) signIn(t *testing.T, host, user, pass string) string {
	t.Helper()
	rec := s.do(http.MethodPost, host, "/auth/login", "", login(user, pass))
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s = %d %s", user, rec.Code, rec.Body)
	}
	return decode[tokenBody](t, rec).AccessToken
}

type userOut struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	InviteLink string `json:"inviteLink"`
	ResetLink  string `json:"resetLink"`
}

type problemOut struct {
	Code string `json:"code"`
}

func want(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if code != "" {
		if got := decode[problemOut](t, rec).Code; got != code {
			t.Fatalf("code = %q, want %q: %s", got, code, rec.Body)
		}
	}
}

func tokenOf(link string) string { return link[strings.Index(link, "token=")+len("token="):] }

func accept(token, pass string) string {
	return `{"token":"` + token + `","password":"` + pass + `"}`
}

func TestUsersAccess(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	plain := s.signIn(t, alphaHost, "plain", password)
	beta := s.signIn(t, betaHost, "betaadmin", password)

	want(t, s.do(http.MethodGet, alphaHost, "/users", "", ""), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodGet, alphaHost, "/users", plain, ""), http.StatusForbidden, "")
	want(t, s.do(http.MethodPost, alphaHost, "/users", plain, `{"username":"x1x","displayName":"X"}`), http.StatusForbidden, "")

	rec := s.do(http.MethodGet, alphaHost, "/users?q=PLA", admin, "")
	want(t, rec, http.StatusOK, "")
	if body := rec.Body.String(); !strings.Contains(body, `"plain"`) || strings.Contains(body, "betaadmin") || strings.Contains(body, "password") {
		t.Fatalf("search body = %s", body)
	}
	// Another institute's user does not exist from here, even for that institute's Admin.
	want(t, s.do(http.MethodGet, betaHost, "/users/"+s.ids["plain"], beta, ""), http.StatusNotFound, "")
	// Reads of user records are audited.
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'users.list'`).Scan(&n); err != nil || n == 0 {
		t.Fatalf("users.list audit rows = %d, %v", n, err)
	}
}

func TestUsersInviteAndAccept(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)

	rec := s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"teacher1","displayName":"Asha Rao","email":"asha@school.test"}`)
	want(t, rec, http.StatusCreated, "")
	u := decode[userOut](t, rec)
	if u.Status != "invited" || !strings.HasPrefix(u.InviteLink, users.AcceptPath+"?token=") {
		t.Fatalf("created = %+v", u)
	}
	token := tokenOf(u.InviteLink)

	// Unique per institute, case-insensitively, for username and email.
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"TEACHER1","displayName":"Other"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"teacher2","displayName":"Other","email":"ASHA@school.test"}`), http.StatusBadRequest, "validation_failed")
	// The same username is free in another institute.
	beta := s.signIn(t, betaHost, "betaadmin", password)
	want(t, s.do(http.MethodPost, betaHost, "/users", beta, `{"username":"teacher1","displayName":"Beta teacher"}`), http.StatusCreated, "")

	// An invited user cannot sign in yet.
	want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("teacher1", "a long enough password")), http.StatusUnauthorized, "")

	// The token never reaches the audit trail.
	var leaked int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE after::text LIKE '%' || $1 || '%'`, token).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("token in audit rows = %d, %v", leaked, err)
	}

	// The token works only on its own institute's host.
	want(t, s.do(http.MethodPost, betaHost, "/auth/invite/accept", "", accept(token, "a long enough password")), http.StatusBadRequest, "invalid_token")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(token, "short")), http.StatusBadRequest, "")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(token, "a long enough password")), http.StatusOK, "")
	s.signIn(t, alphaHost, "teacher1", "a long enough password")

	// A token works once; garbage gets the same answer.
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(token, "another long password")), http.StatusBadRequest, "invalid_token")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept("zz", "another long password")), http.StatusBadRequest, "invalid_token")
}

func TestUsersResetPassword(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	plain := s.signIn(t, alphaHost, "plain", password)
	id := s.ids["plain"]

	first := decode[userOut](t, s.do(http.MethodPost, alphaHost, "/users/"+id+"/reset-password", admin, ""))
	rec := s.do(http.MethodPost, alphaHost, "/users/"+id+"/reset-password", admin, "")
	want(t, rec, http.StatusOK, "")
	second := decode[userOut](t, rec)

	// Reset signs the user out everywhere.
	want(t, s.do(http.MethodGet, alphaHost, "/me/access", plain, ""), http.StatusUnauthorized, "")
	// A newer link cancels the older one.
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(tokenOf(first.ResetLink), "brand new password")), http.StatusBadRequest, "invalid_token")
	// An expired link is refused.
	if _, err := s.adm.Exec(bg, `UPDATE user_invites SET expires_at = now() - interval '1 minute' WHERE used_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(tokenOf(second.ResetLink), "brand new password")), http.StatusBadRequest, "invalid_token")

	third := decode[userOut](t, s.do(http.MethodPost, alphaHost, "/users/"+id+"/reset-password", admin, ""))
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(tokenOf(third.ResetLink), "brand new password")), http.StatusOK, "")
	s.signIn(t, alphaHost, "plain", "brand new password")

	// A disabled user cannot get a reset link (reactivate first), and a link issued before disabling stops working.
	fourth := decode[userOut](t, s.do(http.MethodPost, alphaHost, "/users/"+id+"/reset-password", admin, ""))
	want(t, s.do(http.MethodPost, alphaHost, "/users/"+id+"/deactivate", admin, ""), http.StatusOK, "")
	want(t, s.do(http.MethodPost, alphaHost, "/users/"+id+"/reset-password", admin, ""), http.StatusConflict, "invalid_state")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/invite/accept", "", accept(tokenOf(fourth.ResetLink), "yet another password")), http.StatusBadRequest, "invalid_token")
}

func TestUsersStatusRules(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	manager := s.signIn(t, alphaHost, "manager", password)
	plain := s.signIn(t, alphaHost, "plain", password)
	post := func(token, id, action string) *httptest.ResponseRecorder {
		return s.do(http.MethodPost, alphaHost, "/users/"+id+"/"+action, token, "")
	}

	// Nobody can disable or lock themselves.
	want(t, post(manager, s.ids["manager"], "deactivate"), http.StatusConflict, "self_action")
	want(t, post(manager, s.ids["manager"], "lock"), http.StatusConflict, "self_action")

	// The last active Admin can be neither disabled nor locked, even by someone allowed to manage users.
	want(t, post(manager, s.ids["admin"], "deactivate"), http.StatusConflict, "last_admin")
	want(t, post(manager, s.ids["admin"], "lock"), http.StatusConflict, "last_admin")
	// An Admin who is not active does not count as the second Admin.
	s.grantAdmin(t, s.ids["plain"])
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'disabled' WHERE id = $1::uuid`, s.ids["plain"]); err != nil {
		t.Fatal(err)
	}
	want(t, post(manager, s.ids["admin"], "deactivate"), http.StatusConflict, "last_admin")
	if _, err := s.adm.Exec(bg, `UPDATE users SET status = 'active' WHERE id = $1::uuid`, s.ids["plain"]); err != nil {
		t.Fatal(err)
	}
	// With a second active Admin it is allowed.
	want(t, post(manager, s.ids["plain"], "lock"), http.StatusOK, "")
	want(t, post(manager, s.ids["plain"], "unlock"), http.StatusOK, "")

	// Lock: the user is signed out and cannot sign in; unlock lets them back in, but not with an old session.
	oldRefresh := decode[tokenBody](t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("manager", password))).RefreshToken
	want(t, post(admin, s.ids["manager"], "lock"), http.StatusOK, "")
	want(t, s.do(http.MethodGet, alphaHost, "/me/access", manager, ""), http.StatusUnauthorized, "")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/login", "", login("manager", password)), http.StatusUnauthorized, "")
	want(t, post(admin, s.ids["manager"], "lock"), http.StatusConflict, "invalid_state")
	want(t, post(admin, s.ids["manager"], "reset-password"), http.StatusConflict, "invalid_state")
	want(t, post(admin, s.ids["manager"], "unlock"), http.StatusOK, "")
	want(t, s.do(http.MethodPost, alphaHost, "/auth/refresh", "", `{"refreshToken":"`+oldRefresh+`"}`), http.StatusUnauthorized, "")
	s.signIn(t, alphaHost, "manager", password)

	// Unlock and reactivate never turn a disabled user back on by the side door.
	want(t, post(admin, s.ids["plain"], "deactivate"), http.StatusOK, "")
	want(t, s.do(http.MethodGet, alphaHost, "/me/access", plain, ""), http.StatusUnauthorized, "")
	want(t, post(admin, s.ids["plain"], "unlock"), http.StatusConflict, "invalid_state")
	want(t, post(admin, s.ids["plain"], "deactivate"), http.StatusConflict, "invalid_state")
	rec := post(admin, s.ids["plain"], "reactivate")
	want(t, rec, http.StatusOK, "")
	if got := decode[userOut](t, rec).Status; got != "active" {
		t.Fatalf("reactivated status = %q", got)
	}
	want(t, post(admin, s.ids["plain"], "reactivate"), http.StatusConflict, "invalid_state")

	// A never-signed-in user comes back as invited, not active.
	invited := decode[userOut](t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"newbie","displayName":"New"}`))
	want(t, post(admin, invited.ID, "deactivate"), http.StatusOK, "")
	if got := decode[userOut](t, post(admin, invited.ID, "reactivate")).Status; got != "invited" {
		t.Fatalf("reactivated invited user status = %q", got)
	}

	// Every change is audited.
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action IN ('users.lock','users.unlock','users.deactivate','users.reactivate')`).Scan(&n); err != nil || n < 6 {
		t.Fatalf("status audit rows = %d, %v", n, err)
	}
}

func TestUsersUpdateAndPersonLink(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	id := s.ids["plain"]
	patch := func(body string) *httptest.ResponseRecorder {
		return s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, body)
	}
	want(t, patch(`{"displayName":"Plain Person","phone":"9876543210"}`), http.StatusOK, "")
	want(t, patch(`{"email":"not-an-email"}`), http.StatusBadRequest, "validation_failed")
	// Type and person come together, and the person must exist in this institute.
	want(t, patch(`{"personType":"student"}`), http.StatusBadRequest, "validation_failed")
	want(t, patch(`{"personType":"student","personId":"`+s.ids["admin"]+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+s.ids["betaadmin"], admin, `{"displayName":"x"}`), http.StatusNotFound, "")
}

// TestUsersStaffType: a staff account may be marked teaching or non-teaching (ACA-19), the API returns it, an unknown
// value or one on a student or guardian account is refused, and another institute's user is not reachable. An empty
// value on update means "leave as is" like every other field; `not_set` clears a set staff type (founder, 2026-11-30).
func TestUsersStaffType(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	var student string
	if err := s.adm.QueryRow(bg, `INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth)
		VALUES ($1, 'S-1', 'Asha', 'female', DATE '2015-04-01') RETURNING id::text`, s.tenant["alpha"]).Scan(&student); err != nil {
		t.Fatal(err)
	}
	var guardian string
	if err := s.adm.QueryRow(bg, `INSERT INTO guardians (tenant_id, name, phone) VALUES ($1, 'Sunil', '9800000001') RETURNING id::text`, s.tenant["alpha"]).Scan(&guardian); err != nil {
		t.Fatal(err)
	}
	type out struct {
		ID        string  `json:"id"`
		StaffType *string `json:"staffType"`
	}
	rec := s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"newteacher","displayName":"New Teacher","staffType":"teaching"}`)
	want(t, rec, http.StatusCreated, "")
	created := decode[out](t, rec)
	if created.StaffType == nil || *created.StaffType != "teaching" {
		t.Fatalf("created staffType = %v", created.StaffType)
	}
	rec = s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"newclerk","displayName":"New Clerk"}`)
	want(t, rec, http.StatusCreated, "")
	if decode[out](t, rec).StaffType != nil {
		t.Errorf("staffType must be null until set")
	}
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"badtype","displayName":"X","staffType":"visiting"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"stu1","displayName":"X","staffType":"teaching","personType":"student","personId":"`+student+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"par1","displayName":"X","staffType":"non_teaching","personType":"guardian","personId":"`+guardian+`"}`), http.StatusBadRequest, "validation_failed")

	patch := func(id, body string) *httptest.ResponseRecorder {
		return s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, body)
	}
	rec = patch(created.ID, `{"staffType":"non_teaching"}`)
	want(t, rec, http.StatusOK, "")
	if got := decode[out](t, rec).StaffType; got == nil || *got != "non_teaching" {
		t.Errorf("updated staffType = %v", got)
	}
	want(t, patch(created.ID, `{"staffType":"visiting"}`), http.StatusBadRequest, "validation_failed")
	if got := decode[out](t, patch(created.ID, `{"displayName":"Renamed"}`)).StaffType; got == nil || *got != "non_teaching" {
		t.Errorf("an update that does not mention staffType changed it to %v", got)
	}
	// not_set clears it; leaving it out or sending nothing never does; it is not a value to create an account with
	want(t, s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"notset","displayName":"X","staffType":"not_set"}`), http.StatusBadRequest, "validation_failed")
	rec = patch(created.ID, `{"staffType":"not_set"}`)
	want(t, rec, http.StatusOK, "")
	if got := decode[out](t, rec).StaffType; got != nil {
		t.Errorf("staffType after not_set = %v, want null", *got)
	}
	var stored *string
	if err := s.adm.QueryRow(bg, `SELECT staff_type FROM users WHERE id = $1`, created.ID).Scan(&stored); err != nil || stored != nil {
		t.Errorf("stored staff_type after not_set = %v (%v), want NULL", stored, err)
	}
	want(t, patch(created.ID, `{"staffType":"teaching"}`), http.StatusOK, "")
	// clearing and linking in one request works; a type cannot then be set on the linked account
	rec = s.do(http.MethodPost, alphaHost, "/users", admin, `{"username":"switcher","displayName":"Switcher","staffType":"teaching"}`)
	want(t, rec, http.StatusCreated, "")
	switcher := decode[out](t, rec).ID
	var student2 string
	if err := s.adm.QueryRow(bg, `INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth)
		VALUES ($1, 'S-2', 'Ravi', 'male', DATE '2015-05-01') RETURNING id::text`, s.tenant["alpha"]).Scan(&student2); err != nil {
		t.Fatal(err)
	}
	want(t, patch(switcher, `{"staffType":"not_set","personType":"student","personId":"`+student2+`"}`), http.StatusOK, "")
	want(t, patch(switcher, `{"staffType":"teaching"}`), http.StatusBadRequest, "validation_failed")
	// an account linked to a student or guardian never has a staff type, whether the link comes before or in the same request
	linked := s.ids["plain"]
	want(t, patch(linked, `{"personType":"student","personId":"`+student+`"}`), http.StatusOK, "")
	want(t, patch(linked, `{"staffType":"teaching"}`), http.StatusBadRequest, "validation_failed")
	want(t, patch(created.ID, `{"staffType":"teaching","personType":"student","personId":"`+student+`"}`), http.StatusBadRequest, "validation_failed")
	// and a typed account cannot be linked to a student afterwards
	want(t, patch(created.ID, `{"personType":"student","personId":"`+student+`"}`), http.StatusBadRequest, "validation_failed")
	// another institute's user cannot be typed
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+s.ids["betaadmin"], admin, `{"staffType":"teaching"}`), http.StatusNotFound, "")
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM users WHERE id = $1 AND staff_type IS NOT NULL`, s.ids["betaadmin"]).Scan(&n); err != nil || n != 0 {
		t.Errorf("another institute's user was typed (%d, %v)", n, err)
	}
	// the list and the single read carry the field
	var list struct{ Items []out }
	rec = s.do(http.MethodGet, alphaHost, "/users?q=newteacher", admin, "")
	want(t, rec, http.StatusOK, "")
	list = decode[struct{ Items []out }](t, rec)
	if len(list.Items) != 1 || list.Items[0].StaffType == nil {
		t.Errorf("list = %+v", list)
	}
}
