package apiv1_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type conductOut struct {
	ID          string  `json:"id"`
	StudentID   string  `json:"studentId"`
	Kind        string  `json:"kind"`
	Severity    string  `json:"severity"`
	Description *string `json:"description"`
}

type conductPage struct {
	Items []conductOut `json:"items"`
}

type validationOut struct {
	Code   string `json:"code"`
	Errors []struct {
		Field string `json:"field"`
	} `json:"errors"`
}

func conductBody(student, kind, severity, date, desc string) string {
	return `{"studentId":"` + student + `","kind":"` + kind + `","severity":"` + severity + `","happenedOn":"` + date +
		`","category":"ZZ-CAT-SECRET","description":"` + desc + `","actionTaken":"ZZ-ACTION-SECRET","familyInformed":true}`
}

func TestStudentConductAccessValidationAndAudit(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	betaAdmin := s.signIn(t, betaHost, "betaadmin", password)
	scoped := s.trUser(t, "cdscoped", map[string]string{
		"stu.student_conduct.view": "class_section", "stu.student_conduct.create": "class_section",
		"stu.student_conduct.edit": "class_section", "stu.student_conduct.delete": "class_section"})
	noView := s.trUser(t, "cdnoview", map[string]string{
		"stu.student_conduct.create": "tenant", "stu.student_conduct.edit": "tenant", "stu.student_conduct.delete": "tenant"})

	stu := s.student(t, "alpha", "CD-1")
	stu2 := s.student(t, "alpha", "CD-2")
	const path = "/student-conduct-records"
	const secret = "ZZ-DESC-SECRET"
	const search = "ZZ-SEARCH-TEXT"

	// admin create, list, get, update
	rec := s.do(http.MethodPost, alphaHost, path, admin, conductBody(stu, "misconduct", "minor", "2024-01-15", secret))
	want(t, rec, http.StatusCreated, "")
	id := decode[conductOut](t, rec).ID
	if got := decode[conductPage](t, s.do(http.MethodGet, alphaHost, path+"?studentId="+stu, admin, "")); len(got.Items) != 1 || got.Items[0].ID != id {
		t.Fatalf("list = %+v", got)
	}
	want(t, s.do(http.MethodGet, alphaHost, path+"?q="+url.QueryEscape(search), admin, ""), http.StatusOK, "")
	got := decode[conductOut](t, s.do(http.MethodGet, alphaHost, path+"/"+id, admin, ""))
	if got.Description == nil || *got.Description != secret {
		t.Errorf("get = %+v", got)
	}
	rec = s.do(http.MethodPut, alphaHost, path+"/"+id, admin, conductBody(stu, "merit", "moderate", "2024-01-16", secret+"-2"))
	want(t, rec, http.StatusOK, "")
	if u := decode[conductOut](t, rec); u.Kind != "merit" || u.Severity != "moderate" {
		t.Errorf("update = %+v", u)
	}

	// the student cannot be changed
	rec = s.do(http.MethodPut, alphaHost, path+"/"+id, admin, conductBody(stu2, "merit", "moderate", "2024-01-16", "x"))
	want(t, rec, http.StatusBadRequest, "validation_failed")
	if v := decode[validationOut](t, rec); len(v.Errors) != 1 || v.Errors[0].Field != "studentId" {
		t.Errorf("immutable student errors = %+v (%s)", v, rec.Body)
	}
	if got := decode[conductOut](t, s.do(http.MethodGet, alphaHost, path+"/"+id, admin, "")); got.StudentID != stu {
		t.Errorf("student changed to %s", got.StudentID)
	}

	// validation
	for name, body := range map[string]string{
		"future date":      conductBody(stu, "merit", "minor", "2999-01-01", "x"),
		"long description": conductBody(stu, "merit", "minor", "2024-01-15", strings.Repeat("a", 2001)),
		"bad kind":         conductBody(stu, "praise", "minor", "2024-01-15", "x"),
		"bad severity":     conductBody(stu, "merit", "huge", "2024-01-15", "x"),
	} {
		if rec := s.do(http.MethodPost, alphaHost, path, admin, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}

	// permissions held only for a class section are refused on every operation; no view permission is refused
	own := conductBody(stu, "merit", "minor", "2024-01-15", "x")
	for _, tok := range []string{scoped, noView} {
		want(t, s.do(http.MethodGet, alphaHost, path, tok, ""), http.StatusForbidden, "permission_denied")
		want(t, s.do(http.MethodGet, alphaHost, path+"/"+id, tok, ""), http.StatusForbidden, "permission_denied")
	}
	want(t, s.do(http.MethodPost, alphaHost, path, scoped, own), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodPut, alphaHost, path+"/"+id, scoped, own), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodDelete, alphaHost, path+"/"+id, scoped, ""), http.StatusForbidden, "permission_denied")

	// tenant isolation, both directions
	betaStu := s.student(t, "beta", "CD-9")
	want(t, s.do(http.MethodGet, betaHost, path+"/"+id, betaAdmin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPut, betaHost, path+"/"+id, betaAdmin, conductBody(betaStu, "merit", "minor", "2024-01-15", "x")), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodDelete, betaHost, path+"/"+id, betaAdmin, ""), http.StatusNotFound, "not_found")
	rec = s.do(http.MethodPost, betaHost, path, betaAdmin, conductBody(betaStu, "merit", "minor", "2024-01-15", "x"))
	want(t, rec, http.StatusCreated, "")
	betaID := decode[conductOut](t, rec).ID
	want(t, s.do(http.MethodGet, alphaHost, path+"/"+betaID, admin, ""), http.StatusNotFound, "not_found")
	if l := decode[conductPage](t, s.do(http.MethodGet, betaHost, path, betaAdmin, "")); len(l.Items) != 1 || l.Items[0].ID != betaID {
		t.Errorf("beta list = %+v", l)
	}

	// delete: the record is gone from get, update, delete and list
	want(t, s.do(http.MethodDelete, alphaHost, path+"/"+id, admin, ""), http.StatusNoContent, "")
	want(t, s.do(http.MethodGet, alphaHost, path+"/"+id, admin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPut, alphaHost, path+"/"+id, admin, own), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodDelete, alphaHost, path+"/"+id, admin, ""), http.StatusNotFound, "not_found")
	if l := decode[conductPage](t, s.do(http.MethodGet, alphaHost, path+"?studentId="+stu, admin, "")); len(l.Items) != 0 {
		t.Errorf("list after delete = %+v", l)
	}

	// audit: reads are logged, and no audit row carries the child's text or the search text
	for _, action := range []string{"student_conduct.list", "student_conduct.view", "student_conduct.create", "student_conduct.update", "student_conduct.delete"} {
		var n int
		if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil || n < 1 {
			t.Errorf("audit %s = %d (%v)", action, n, err)
		}
	}
	for _, text := range []string{"ZZ-DESC-SECRET", "ZZ-ACTION-SECRET", "ZZ-CAT-SECRET", search} {
		var n int
		err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'student_conduct%'
			AND (before::text LIKE $1 OR after::text LIKE $1 OR meta::text LIKE $1 OR resource_id LIKE $1)`, "%"+text+"%").Scan(&n)
		if err != nil || n != 0 {
			t.Errorf("%q appears in %d audit rows (%v)", text, n, err)
		}
	}
}
