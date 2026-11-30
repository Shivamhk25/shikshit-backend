package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// Founder A-35 follow-ups: a parent sees their child's photo through a short link; a student account sees its own
// profile, calendar and photo, and nobody else's.

func photoPath(id string) string { return "/me/children/" + id + "/photo" }

// givePhoto uploads a photo for the student as the admin, the way the Students screen does.
func (s usersStack) givePhoto(t *testing.T, student string) string {
	t.Helper()
	admin := s.signIn(t, alphaHost, "admin", password)
	up := s.beginPhoto(t, alphaHost, admin, student, `{"contentType":"image/jpeg","sizeBytes":611}`)
	key := s.store.put(t, up.UploadURL, jpeg)
	want(t, s.do(http.MethodPut, alphaHost, "/students/"+student+"/photo", admin, `{"fileId":"`+up.FileID+`"}`), http.StatusNoContent, "")
	return key
}

// studentAccount makes "pupil", an active account, and links it to the student through PATCH /users, which gives it
// the Student role (student_link).
func (s usersStack) studentAccount(t *testing.T, student string) string {
	t.Helper()
	hash, err := identity.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := s.adm.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status, password_hash) VALUES ($1, 'pupil', 'Pupil', 'active', $2) RETURNING id::text`,
		s.tenant["alpha"], hash).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s.ids["pupil"] = id
	admin := s.signIn(t, alphaHost, "admin", password)
	want(t, s.do(http.MethodPatch, alphaHost, "/users/"+id, admin, fmt.Sprintf(`{"personType":"student","personId":%q}`, student)), http.StatusOK, "")
	return s.signIn(t, alphaHost, "pupil", password)
}

type accessUserOut struct {
	User struct {
		PersonType *string `json:"personType"`
		StudentID  *string `json:"studentId"`
	} `json:"user"`
}

func TestAParentSeesTheirChildsPhoto(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	parent := s.signIn(t, alphaHost, "parent1", password)
	other := s.signIn(t, alphaHost, "parent2", password)

	// no photo yet
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), parent, ""), http.StatusNotFound, "not_found")
	key := s.givePhoto(t, f.student["asha"])
	s.givePhoto(t, f.student["meera"])

	rec := s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), parent, "")
	want(t, rec, http.StatusOK, "")
	link := decode[struct {
		URL       string `json:"url"`
		ExpiresAt string `json:"expiresAt"`
	}](t, rec)
	if !strings.Contains(link.URL, key) || !strings.Contains(link.URL, "ttl=5m0s") || link.ExpiresAt == "" {
		t.Fatalf("photo link = %+v", link)
	}
	if n := s.audits(t, "students.photo_view", "parent1", f.student["asha"]); n != 1 {
		t.Errorf("parent photo views audited = %d, want 1", n)
	}

	// another family's child, a child behind "no access", a malformed id: 404 and nothing audited
	for _, id := range []string{f.student["meera"], f.student["bina"], "not-a-uuid"} {
		want(t, s.do(http.MethodGet, alphaHost, photoPath(id), parent, ""), http.StatusNotFound, "not_found")
	}
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), other, ""), http.StatusNotFound, "not_found")
	if n := s.audits(t, "students.photo_view", "parent1", f.student["meera"]) + s.audits(t, "students.photo_view", "parent2", f.student["asha"]); n != 0 {
		t.Errorf("refused photo reads audited: %d", n)
	}
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["meera"]), other, ""), http.StatusOK, "")
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = true WHERE id = $1::uuid`, f.link["sunil-asha"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), parent, ""), http.StatusNotFound, "not_found")
	if _, err := s.adm.Exec(bg, `UPDATE student_guardians SET no_access = false WHERE id = $1::uuid`, f.link["sunil-asha"]); err != nil {
		t.Fatal(err)
	}

	// the switcher permission taken away: 403
	if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, 'slf.child_switcher.view', 'deny', 'test')`,
		s.tenant["alpha"], s.ids["parent1"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), parent, ""), http.StatusForbidden, "permission_denied")
}

func TestAStudentSeesOnlyTheirOwnProfileCalendarAndPhoto(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	s.givePhoto(t, f.student["asha"])
	s.givePhoto(t, f.student["ravi"])
	pupil := s.studentAccount(t, f.student["asha"])

	rec := s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), pupil, "")
	want(t, rec, http.StatusOK, "")
	if !strings.Contains(rec.Body.String(), `"relation":null`) || !strings.Contains(rec.Body.String(), `"name":"asha Devi Rao"`) {
		t.Errorf("own profile = %s", rec.Body)
	}
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), pupil, ""), http.StatusOK, "")
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), pupil, ""), http.StatusOK, "")
	for _, a := range []string{"slf.child_profile.read", "slf.attendance_calendar.read", "students.photo_view"} {
		if n := s.audits(t, a, "pupil", f.student["asha"]); n != 1 {
			t.Errorf("%s audited %d times, want 1", a, n)
		}
	}

	// a classmate (with a photo), another institute's student, a malformed id: 404
	for _, id := range []string{f.student["ravi"], f.student["bina"], "x"} {
		want(t, s.do(http.MethodGet, alphaHost, profilePath(id), pupil, ""), http.StatusNotFound, "not_found")
		want(t, s.do(http.MethodGet, alphaHost, calendarPath(id, "2025-06"), pupil, ""), http.StatusNotFound, "not_found")
		want(t, s.do(http.MethodGet, alphaHost, photoPath(id), pupil, ""), http.StatusNotFound, "not_found")
	}
	// the child switcher stays parents-only, so fees stay hidden from students
	rec = s.do(http.MethodGet, alphaHost, "/me/children", pupil, "")
	want(t, rec, http.StatusOK, "")
	if strings.Contains(rec.Body.String(), f.student["asha"]) {
		t.Errorf("a student's /me/children lists children: %s", rec.Body)
	}

	// /me/access says who the account is
	acc := decode[accessUserOut](t, s.do(http.MethodGet, alphaHost, "/me/access", pupil, ""))
	if acc.User.PersonType == nil || *acc.User.PersonType != "student" || acc.User.StudentID == nil || *acc.User.StudentID != f.student["asha"] {
		t.Errorf("student /me/access user = %+v", acc.User)
	}
	for user, wantType := range map[string]string{"admin": "", "parent1": "guardian"} {
		rec := s.do(http.MethodGet, alphaHost, "/me/access", s.signIn(t, alphaHost, user, password), "")
		if !strings.Contains(rec.Body.String(), `"studentId":null`) {
			t.Errorf("%s /me/access has no studentId null: %s", user, rec.Body)
		}
		acc := decode[accessUserOut](t, rec)
		if (wantType == "" && acc.User.PersonType != nil) || (wantType != "" && (acc.User.PersonType == nil || *acc.User.PersonType != wantType)) || acc.User.StudentID != nil {
			t.Errorf("%s /me/access user = %+v", user, acc.User)
		}
	}

	// the school takes the calendar off the Student role's account: 403 for the calendar only
	if _, err := s.adm.Exec(bg, `INSERT INTO user_permission_overrides (tenant_id, user_id, permission_code, effect, reason) VALUES ($1, $2::uuid, 'slf.attendance_calendar.view', 'deny', 'test')`,
		s.tenant["alpha"], s.ids["pupil"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), pupil, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), pupil, ""), http.StatusOK, "")

	// without the Student role: 403 on all three
	if _, err := s.adm.Exec(bg, `DELETE FROM user_roles WHERE user_id = $1::uuid`, s.ids["pupil"]); err != nil {
		t.Fatal(err)
	}
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["asha"]), pupil, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodGet, alphaHost, photoPath(f.student["asha"]), pupil, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodGet, alphaHost, calendarPath(f.student["asha"], "2025-06"), pupil, ""), http.StatusForbidden, "permission_denied")
}

// The self rule needs person_type 'student': an account linked to a guardian whose id happens to equal a student's
// id does not see that student (ids of different tables can coincide; only the type says which table person_id is).
func TestTheSelfRuleNeedsAStudentLink(t *testing.T) {
	s := newUsersStack(t)
	f := s.slfFixture(t)
	if _, err := s.adm.Exec(bg, `INSERT INTO guardians (id, tenant_id, name, phone) VALUES ($1::uuid, $2, 'Twin id', '9800000009')`, f.student["meera"], s.tenant["alpha"]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adm.Exec(bg, `UPDATE users SET person_type = 'guardian', person_id = $2::uuid WHERE id = $1::uuid`, s.ids["parent2"], f.student["meera"]); err != nil {
		t.Fatal(err)
	}
	parent := s.signIn(t, alphaHost, "parent2", password)
	want(t, s.do(http.MethodGet, alphaHost, profilePath(f.student["meera"]), parent, ""), http.StatusNotFound, "not_found")
}
