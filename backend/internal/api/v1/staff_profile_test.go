package apiv1_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

type staffProfileOut struct {
	UserID            string    `json:"userId"`
	LegalName         string    `json:"legalName"`
	LoginEmail        *string   `json:"loginEmail"`
	Roles             []string  `json:"roles"`
	StaffType         *string   `json:"staffType"`
	EmployeeCode      *string   `json:"employeeCode"`
	JoinedOn          *string   `json:"joinedOn"`
	PreferredName     *string   `json:"preferredName"`
	PersonalPhone     *string   `json:"personalPhone"`
	PersonalEmail     *string   `json:"personalEmail"`
	Address           *string   `json:"address"`
	EmergencyContacts []contact `json:"emergencyContacts"`
}

type contact struct {
	Name     string `json:"name"`
	Relation string `json:"relation"`
	Phone    string `json:"phone"`
}

type staffDocOut struct {
	ID          string `json:"id"`
	UserID      string `json:"userId"`
	Title       string `json:"title"`
	ContentType string `json:"contentType"`
	SizeBytes   int64  `json:"sizeBytes"`
}

type staffDocListOut struct {
	Items []staffDocOut `json:"items"`
}

type fieldProblemOut struct {
	Code   string `json:"code"`
	Errors []struct {
		Field string `json:"field"`
		Code  string `json:"code"`
	} `json:"errors"`
}

// newStaffStack is the users stack with the Staff self-service module on for alpha (beta keeps it off).
func newStaffStack(t *testing.T) usersStack {
	t.Helper()
	s := newUsersStack(t)
	if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'stf')`, s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	return s
}

// roleUser adds an alpha account holding the institute's role with the given template code and signs it in.
func (s usersStack) roleUser(t *testing.T, name, roleCode string) (string, string) {
	t.Helper()
	hash, err := identity.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	var uid string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, email, status, password_hash) VALUES ($1, $2::text, $3::text, $2::text || '@school.test', 'active', $4) RETURNING id::text`,
		s.tenant["alpha"], name, "Legal "+name, hash).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	tag, err := s.adm.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2::uuid, id FROM roles WHERE tenant_id = $1 AND code = $3 AND deleted_at IS NULL`, s.tenant["alpha"], uid, roleCode)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("role %s: %v", roleCode, err)
	}
	return uid, s.signIn(t, alphaHost, name, password)
}

func (s usersStack) auditBy(t *testing.T, action, actor, resource string) int {
	t.Helper()
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = $1 AND actor_id = $2::uuid AND resource_id = $3`, action, actor, resource).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// uploadStaffDoc plays the whole flow for one of the signed-in account's documents.
func (s usersStack) uploadStaffDoc(t *testing.T, tok, contentType string, content []byte, title string) (staffDocOut, string) {
	t.Helper()
	rec := s.do(http.MethodPost, alphaHost, "/me/documents/upload", tok, `{"contentType":"`+contentType+`","sizeBytes":`+strconv.Itoa(len(content))+`}`)
	want(t, rec, http.StatusCreated, "")
	up := decode[uploadOut](t, rec)
	key := s.store.put(t, up.UploadURL, content)
	rec = s.do(http.MethodPost, alphaHost, "/me/documents", tok, `{"fileId":"`+up.FileID+`","title":"`+title+`"}`)
	want(t, rec, http.StatusCreated, "")
	return decode[staffDocOut](t, rec), key
}

func TestStaffProfileIsReadAndEditedBySelf(t *testing.T) {
	s := newStaffStack(t)
	uid, tok := s.roleUser(t, "tara", "teacher")

	rec := s.do(http.MethodGet, alphaHost, "/me/profile", tok, "")
	want(t, rec, http.StatusOK, "")
	p := decode[staffProfileOut](t, rec)
	if p.UserID != uid || p.LegalName != "Legal tara" || p.LoginEmail == nil || *p.LoginEmail != "tara@school.test" || strings.Join(p.Roles, ",") != "Teacher" ||
		p.StaffType != nil || p.EmployeeCode != nil || p.JoinedOn != nil || p.PreferredName != nil || p.EmergencyContacts == nil || len(p.EmergencyContacts) != 0 {
		t.Fatalf("profile = %+v", p)
	}
	if n := s.auditBy(t, "staff_profile.view", uid, uid); n != 1 {
		t.Fatalf("profile reads audited = %d", n)
	}

	rec = s.do(http.MethodPatch, alphaHost, "/me/profile", tok, `{"preferredName":" Tara ","personalPhone":"+91 98765 43210","personalEmail":"tara@home.test","address":"12 MG Road, Pune",
		"emergencyContacts":[{"name":"Ravi","relation":"Brother","phone":"98765 00000"}]}`)
	want(t, rec, http.StatusOK, "")
	p = decode[staffProfileOut](t, rec)
	if p.PreferredName == nil || *p.PreferredName != "Tara" || *p.PersonalPhone != "+91 98765 43210" || *p.Address != "12 MG Road, Pune" ||
		len(p.EmergencyContacts) != 1 || p.EmergencyContacts[0] != (contact{"Ravi", "Brother", "98765 00000"}) {
		t.Fatalf("after change = %+v", p)
	}
	// a field left out keeps its value, an empty string clears it
	p = decode[staffProfileOut](t, s.do(http.MethodPatch, alphaHost, "/me/profile", tok, `{"address":""}`))
	if p.Address != nil || p.PreferredName == nil || *p.PreferredName != "Tara" || len(p.EmergencyContacts) != 1 {
		t.Fatalf("after clearing address = %+v", p)
	}
	if p = decode[staffProfileOut](t, s.do(http.MethodGet, alphaHost, "/me/profile", tok, "")); p.PersonalEmail == nil || *p.PersonalEmail != "tara@home.test" || p.Address != nil {
		t.Fatalf("read back = %+v", p)
	}
	// the audit keeps which fields changed, never the values
	if n := s.auditBy(t, "staff_profile.update", uid, uid); n != 2 {
		t.Fatalf("changes audited = %d", n)
	}
	var leaked int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'staff_profile.%' AND (after::text LIKE '%98765%' OR after::text LIKE '%MG Road%')`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("audit carries values: %d (%v)", leaked, err)
	}
	// wrong values change nothing
	want(t, s.do(http.MethodPatch, alphaHost, "/me/profile", tok, `{"preferredName":"Tee","personalEmail":"not an email"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPatch, alphaHost, "/me/profile", tok, `{"personalPhone":"call me"}`), http.StatusBadRequest, "validation_failed")
	if p = decode[staffProfileOut](t, s.do(http.MethodGet, alphaHost, "/me/profile", tok, "")); *p.PreferredName != "Tara" {
		t.Fatalf("a refused change was applied: %+v", p)
	}
}

func TestStaffProfileRefusesReadOnlyFields(t *testing.T) {
	s := newStaffStack(t)
	_, tok := s.roleUser(t, "tara", "teacher")
	for _, body := range []string{
		`{"legalName":"Someone Else"}`, `{"loginEmail":"x@y.test"}`, `{"roles":["Admin"]}`, `{"staffType":"teaching"}`,
		`{"employeeCode":"E-1"}`, `{"joinedOn":"2020-01-01"}`, `{"userId":"00000000-0000-0000-0000-000000000000"}`,
		`{"preferredName":"Tara","employeeCode":"E-1"}`,
	} {
		want(t, s.do(http.MethodPatch, alphaHost, "/me/profile", tok, body), http.StatusBadRequest, "read_only_field")
	}
	if p := decode[staffProfileOut](t, s.do(http.MethodGet, alphaHost, "/me/profile", tok, "")); p.PreferredName != nil || p.LegalName != "Legal tara" || strings.Join(p.Roles, ",") != "Teacher" {
		t.Fatalf("a refused change was applied: %+v", p)
	}
	var rows int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM staff_profiles`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("profile rows = %d (%v)", rows, err)
	}
}

func TestStaffEmergencyContactsAreLimitedAndChecked(t *testing.T) {
	s := newStaffStack(t)
	_, tok := s.roleUser(t, "tara", "teacher")
	c := `{"name":"Ravi","relation":"Brother","phone":"9876500000"}`
	fieldErr := func(body, field, code string) {
		t.Helper()
		rec := s.do(http.MethodPatch, alphaHost, "/me/profile", tok, body)
		want(t, rec, http.StatusBadRequest, "validation_failed")
		got := decode[fieldProblemOut](t, rec)
		for _, e := range got.Errors {
			if e.Field == field && e.Code == code {
				return
			}
		}
		t.Fatalf("%s: errors = %+v, want %s/%s", body, got.Errors, field, code)
	}
	fieldErr(`{"emergencyContacts":[`+c+`,`+c+`,`+c+`,`+c+`]}`, "emergencyContacts", "too_many")
	fieldErr(`{"emergencyContacts":[{"name":"","relation":"Brother","phone":"9876500000"}]}`, "emergencyContacts[0].name", "invalid")
	fieldErr(`{"emergencyContacts":[`+c+`,{"name":"Asha","relation":"","phone":"9876500000"}]}`, "emergencyContacts[1].relation", "invalid")
	fieldErr(`{"emergencyContacts":[{"name":"Asha","relation":"Mother","phone":"12-34"}]}`, "emergencyContacts[0].phone", "invalid")
	fieldErr(`{"emergencyContacts":[{"name":"Asha","relation":"Mother","phone":"98765abc00"}]}`, "emergencyContacts[0].phone", "invalid")

	rec := s.do(http.MethodPatch, alphaHost, "/me/profile", tok, `{"emergencyContacts":[`+c+`,`+c+`,`+c+`]}`)
	want(t, rec, http.StatusOK, "")
	if p := decode[staffProfileOut](t, rec); len(p.EmergencyContacts) != 3 {
		t.Fatalf("contacts = %+v", p.EmergencyContacts)
	}
	if p := decode[staffProfileOut](t, s.do(http.MethodPatch, alphaHost, "/me/profile", tok, `{"emergencyContacts":[]}`)); len(p.EmergencyContacts) != 0 {
		t.Fatalf("contacts after clearing = %+v", p.EmergencyContacts)
	}
	// the database refuses a fourth contact too, whatever the API does
	if _, err := s.adm.Exec(bg, `UPDATE staff_profiles SET emergency_contacts = '[{},{},{},{}]'::jsonb`); err == nil {
		t.Fatal("the database accepted four emergency contacts")
	}
}

func TestStaffProfilePermissions(t *testing.T) {
	s := newStaffStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	staffOps := func(tok string, status int) {
		t.Helper()
		const doc = "/me/documents/00000000-0000-0000-0000-000000000001"
		for _, r := range []struct{ method, path, body string }{
			{http.MethodGet, "/me/profile", ""},
			{http.MethodPatch, "/me/profile", `{"preferredName":"X"}`},
			{http.MethodGet, "/me/documents", ""},
			{http.MethodPost, "/me/documents/upload", `{"contentType":"application/pdf","sizeBytes":10}`},
			{http.MethodPost, "/me/documents", `{"fileId":"00000000-0000-0000-0000-000000000001","title":"x"}`},
			{http.MethodGet, doc + "/download", ""},
			{http.MethodDelete, doc, ""},
		} {
			rec := s.do(r.method, alphaHost, r.path, tok, r.body)
			if status == http.StatusOK {
				if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized || rec.Code >= 500 {
					t.Fatalf("%s %s = %d: %s", r.method, r.path, rec.Code, rec.Body)
				}
				continue
			}
			want(t, rec, status, "permission_denied")
		}
	}
	// every staff role template holds stf.my_profile.*; Admin holds everything
	for _, role := range []string{"teacher", "principal", "registrar", "accountant", "librarian", "driver", "nurse", "security_guard"} {
		_, tok := s.roleUser(t, "u_"+role, role)
		staffOps(tok, http.StatusOK)
	}
	staffOps(admin, http.StatusOK)
	// families and accounts without the permission get 403
	for _, role := range []string{"parent", "student"} {
		_, tok := s.roleUser(t, "u_"+role, role)
		staffOps(tok, http.StatusForbidden)
	}
	staffOps(s.docUser(t, "nostf", map[string]string{"iam.users.view": "tenant"}), http.StatusForbidden)
	// the template grants are explicit, not only through stf.*.*
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_template_permissions WHERE permission_code LIKE 'stf.my_profile.%' AND template_code IN ('parent', 'student')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("family templates hold stf.my_profile: %d (%v)", n, err)
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_template_permissions WHERE permission_code LIKE 'stf.my_profile.%' AND template_code = 'teacher'`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("teacher template stf.my_profile grants = %d (%v)", n, err)
	}
	// with the module off (beta) the screens do not exist
	want(t, s.do(http.MethodGet, betaHost, "/me/profile", s.signIn(t, betaHost, "betaadmin", password), ""), http.StatusNotFound, "not_found")
}

func TestStaffDocumentsAreTheirOwnersOnly(t *testing.T) {
	s := newStaffStack(t)
	aID, a := s.roleUser(t, "tara", "teacher")
	_, b := s.roleUser(t, "tom", "teacher")

	doc, key := s.uploadStaffDoc(t, a, "application/pdf", pdfBytes, "PAN card")
	if doc.UserID != aID || doc.Title != "PAN card" || doc.ContentType != "application/pdf" || doc.SizeBytes != int64(len(pdfBytes)) ||
		!strings.HasPrefix(key, "t/"+s.tenant["alpha"]+"/staff_document/"+aID+"/") {
		t.Fatalf("doc = %+v key = %s", doc, key)
	}
	if list := decode[staffDocListOut](t, s.do(http.MethodGet, alphaHost, "/me/documents", a, "")).Items; len(list) != 1 || list[0].ID != doc.ID {
		t.Fatalf("owner list = %+v", list)
	}
	// someone else sees nothing and cannot open, delete or confirm it
	if list := decode[staffDocListOut](t, s.do(http.MethodGet, alphaHost, "/me/documents", b, "")).Items; len(list) != 0 {
		t.Fatalf("another account lists %+v", list)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/me/documents/"+doc.ID+"/download", b, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodDelete, alphaHost, "/me/documents/"+doc.ID, b, ""), http.StatusNotFound, "not_found")
	up := decode[uploadOut](t, s.do(http.MethodPost, alphaHost, "/me/documents/upload", a, `{"contentType":"image/png","sizeBytes":`+strconv.Itoa(len(pngBytes))+`}`))
	s.store.put(t, up.UploadURL, pngBytes)
	want(t, s.do(http.MethodPost, alphaHost, "/me/documents", b, `{"fileId":"`+up.FileID+`","title":"mine now"}`), http.StatusNotFound, "not_found")

	// the owner opens it (5 minutes, PDF as an attachment) and deletes it
	rec := s.do(http.MethodGet, alphaHost, "/me/documents/"+doc.ID+"/download", a, "")
	want(t, rec, http.StatusOK, "")
	if link := decode[docLinkOut](t, rec); link.Disposition != "attachment" || !strings.Contains(link.URL, "ttl=5m0s") || !strings.Contains(link.URL, key) {
		t.Fatalf("link = %+v", link)
	}
	if n := s.auditBy(t, "staff_documents.download", aID, doc.ID); n != 1 {
		t.Fatalf("downloads audited = %d", n)
	}
	want(t, s.do(http.MethodDelete, alphaHost, "/me/documents/"+doc.ID, a, ""), http.StatusNoContent, "")
	if _, _, err := s.store.Head(bg, key, 1); err == nil {
		t.Fatal("a deleted document must be removed from storage")
	}
	want(t, s.do(http.MethodGet, alphaHost, "/me/documents/"+doc.ID+"/download", a, ""), http.StatusNotFound, "not_found")
}

func TestStaffDocumentUploadLimits(t *testing.T) {
	s := newStaffStack(t)
	_, tok := s.roleUser(t, "tara", "teacher")
	begin := func(contentType string, size int) *httptest.ResponseRecorder {
		return s.do(http.MethodPost, alphaHost, "/me/documents/upload", tok, `{"contentType":"`+contentType+`","sizeBytes":`+strconv.Itoa(size)+`}`)
	}
	want(t, begin("application/pdf", 5<<20+1), http.StatusBadRequest, "not_allowed")
	want(t, begin("text/html", 100), http.StatusBadRequest, "not_allowed")
	want(t, begin("image/webp", 100), http.StatusBadRequest, "not_allowed")
	want(t, begin("application/pdf", 0), http.StatusBadRequest, "not_allowed")
	want(t, begin("application/pdf", 5<<20), http.StatusCreated, "")

	// the real bytes decide: a PNG declared as a PDF is refused and removed
	up := decode[uploadOut](t, begin("application/pdf", len(pngBytes)))
	key := s.store.put(t, up.UploadURL, pngBytes)
	want(t, s.do(http.MethodPost, alphaHost, "/me/documents", tok, `{"fileId":"`+up.FileID+`","title":"x"}`), http.StatusBadRequest, "bad_upload")
	if _, _, err := s.store.Head(bg, key, 1); err == nil {
		t.Fatal("a refused upload must be removed from storage")
	}
	// more than 5 MB arrived although less was declared
	up = decode[uploadOut](t, begin("application/pdf", 100))
	s.store.put(t, up.UploadURL, append(append([]byte{}, pdfBytes...), make([]byte, 5<<20)...))
	want(t, s.do(http.MethodPost, alphaHost, "/me/documents", tok, `{"fileId":"`+up.FileID+`","title":"x"}`), http.StatusBadRequest, "bad_upload")
	// a bad title leaves the upload usable
	up = decode[uploadOut](t, begin("image/png", len(pngBytes)))
	s.store.put(t, up.UploadURL, pngBytes)
	want(t, s.do(http.MethodPost, alphaHost, "/me/documents", tok, `{"fileId":"`+up.FileID+`","title":"`+strings.Repeat("x", 121)+`"}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodPost, alphaHost, "/me/documents", tok, `{"fileId":"`+up.FileID+`","title":"Degree"}`), http.StatusCreated, "")
}

func TestAdminReadsAStaffMembersDocumentsAudited(t *testing.T) {
	s := newStaffStack(t)
	adminID := s.ids["admin"]
	admin := s.signIn(t, alphaHost, "admin", password)
	aID, a := s.roleUser(t, "tara", "teacher")
	_, b := s.roleUser(t, "tom", "teacher")
	doc, _ := s.uploadStaffDoc(t, a, "image/png", pngBytes, "Aadhaar")

	rec := s.do(http.MethodGet, alphaHost, "/users/"+aID+"/documents", admin, "")
	want(t, rec, http.StatusOK, "")
	if list := decode[staffDocListOut](t, rec).Items; len(list) != 1 || list[0].ID != doc.ID {
		t.Fatalf("admin list = %+v", list)
	}
	if n := s.auditBy(t, "staff_documents.list", adminID, aID); n != 1 {
		t.Fatalf("admin list audited = %d", n)
	}
	rec = s.do(http.MethodGet, alphaHost, "/users/"+aID+"/documents/"+doc.ID+"/download", admin, "")
	want(t, rec, http.StatusOK, "")
	if link := decode[docLinkOut](t, rec); link.Disposition != "inline" || link.ContentType != "image/png" {
		t.Fatalf("admin link = %+v", link)
	}
	if n := s.auditBy(t, "staff_documents.download", adminID, doc.ID); n != 1 {
		t.Fatalf("admin download audited = %d", n)
	}
	// the document belongs to that user only; an unknown user is 404; a colleague without iam.users.view is 403
	want(t, s.do(http.MethodGet, alphaHost, "/users/"+s.ids["plain"]+"/documents/"+doc.ID+"/download", admin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, "/users/00000000-0000-0000-0000-000000000009/documents", admin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, "/users/"+aID+"/documents", b, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodGet, alphaHost, "/users/"+aID+"/documents/"+doc.ID+"/download", b, ""), http.StatusForbidden, "permission_denied")
	// another institute's admin cannot reach it
	beta := s.signIn(t, betaHost, "betaadmin", password)
	if rec := s.do(http.MethodGet, betaHost, "/users/"+aID+"/documents", beta, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("beta admin = %d %s", rec.Code, rec.Body)
	}
}
