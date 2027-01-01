package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
)

type maskItem struct {
	Resource       string `json:"resource"`
	Field          string `json:"field"`
	DefaultVisible bool   `json:"defaultVisible"`
	Visible        bool   `json:"visible"`
	Overridden     bool   `json:"overridden"`
}

type addressOut struct {
	ID       string  `json:"id"`
	Line1    string  `json:"line1"`
	Line2    *string `json:"line2"`
	Postcode *string `json:"postcode"`
	City     string  `json:"city"`
}

const addrRes, addrField = "stu.student_addresses", "street_address"

func maskBody(visible bool) string {
	return fmt.Sprintf(`{"items":[{"resource":%q,"field":%q,"visible":%t}]}`, addrRes, addrField, visible)
}

func (s usersStack) masksOf(t *testing.T, token string) []string {
	t.Helper()
	acc := decode[accessBody](t, s.do(http.MethodGet, alphaHost, "/me/access", token, ""))
	return acc.FieldMask[addrRes]
}

// TestFieldMasksStreetAddress covers IAM-07 end to end: hidden by default for every role (open question P-5), shown
// after the Admin role is set to show it, hidden again, every change audited, and the access payload says so.
func TestFieldMasksStreetAddress(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	var student, addr string
	if err := s.adm.QueryRow(bg, `INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth)
		VALUES ($1, 'R1', 'Asha', 'female', DATE '2015-01-01') RETURNING id::text`, s.tenant["alpha"]).Scan(&student); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO student_addresses (tenant_id, student_id, kind, line1, line2, city, postcode, country)
		VALUES ($1, $2::uuid, 'home', '12 Lake Road', 'Flat 4', 'Pune', '411001', 'India') RETURNING id::text`, s.tenant["alpha"], student).Scan(&addr); err != nil {
		t.Fatal(err)
	}
	adminRole := s.roleByCode(t, admin, "admin")

	assertMasked := func(step string) {
		t.Helper()
		if got := s.masksOf(t, admin); len(got) != 1 || got[0] != addrField {
			t.Fatalf("%s: access fieldMasks = %v", step, got)
		}
		one := decode[addressOut](t, s.do(http.MethodGet, alphaHost, "/student-addresses/"+addr, admin, ""))
		if one.Line1 != "" || one.Line2 != nil || one.Postcode != nil || one.City != "Pune" {
			t.Fatalf("%s: single read leaks: %+v", step, one)
		}
		list := decode[itemsOut[addressOut]](t, s.do(http.MethodGet, alphaHost, "/student-addresses", admin, ""))
		if len(list.Items) != 1 || list.Items[0].Line1 != "" || list.Items[0].Line2 != nil || list.Items[0].Postcode != nil {
			t.Fatalf("%s: list leaks: %+v", step, list.Items)
		}
	}
	// The default is restrictive, even for Admin.
	assertMasked("default")

	// A write answers without the hidden fields too.
	rec := s.do(http.MethodPut, alphaHost, "/student-addresses/"+addr, admin,
		fmt.Sprintf(`{"studentId":%q,"kind":"home","line1":"99 New Road","city":"Pune","country":"India"}`, student))
	want(t, rec, http.StatusOK, "")
	if got := decode[addressOut](t, rec); got.Line1 != "" {
		t.Fatalf("update response leaks line1 %q", got.Line1)
	}

	items := decode[itemsOut[maskItem]](t, s.do(http.MethodGet, alphaHost, "/roles/"+adminRole.ID+"/field-masks", admin, ""))
	if len(items.Items) != 1 || items.Items[0].Visible || items.Items[0].DefaultVisible || items.Items[0].Overridden {
		t.Fatalf("default settings = %+v", items.Items)
	}

	// Show it to the Admin role: the next read has the field.
	got := decode[itemsOut[maskItem]](t, s.do(http.MethodPut, alphaHost, "/roles/"+adminRole.ID+"/field-masks", admin, maskBody(true)))
	if !got.Items[0].Visible || !got.Items[0].Overridden {
		t.Fatalf("after show = %+v", got.Items)
	}
	if m := s.masksOf(t, admin); len(m) != 0 {
		t.Fatalf("masks after show = %v", m)
	}
	one := decode[addressOut](t, s.do(http.MethodGet, alphaHost, "/student-addresses/"+addr, admin, ""))
	if one.Line1 != "99 New Road" || one.City != "Pune" {
		t.Fatalf("shown read = %+v", one)
	}

	// Hide it again: gone at once.
	want(t, s.do(http.MethodPut, alphaHost, "/roles/"+adminRole.ID+"/field-masks", admin, maskBody(false)), http.StatusOK, "")
	assertMasked("hidden again")

	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'field_masks.replace' AND resource_id = $1`, adminRole.ID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("audit entries = %d, %v", n, err)
	}
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action LIKE 'student_addresses.%'`).Scan(&n); err != nil || n == 0 {
		t.Fatalf("address reads are not audited: %d, %v", n, err)
	}
}

func TestFieldMasksAccessAndValidation(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	rolemgr := s.signIn(t, alphaHost, "rolemgr", password) // manages roles, no iam.field_masks permission
	adminRole := s.roleByCode(t, admin, "admin")
	var betaRole string
	if err := s.adm.QueryRow(bg, `SELECT id::text FROM roles WHERE tenant_id = $1 AND code = 'admin'`, s.tenant["beta"]).Scan(&betaRole); err != nil {
		t.Fatal(err)
	}
	path := "/roles/" + adminRole.ID + "/field-masks"

	want(t, s.do(http.MethodGet, alphaHost, path, rolemgr, ""), http.StatusForbidden, "")
	want(t, s.do(http.MethodPut, alphaHost, path, rolemgr, maskBody(true)), http.StatusForbidden, "")
	// Another institute's role does not exist here.
	want(t, s.do(http.MethodGet, alphaHost, "/roles/"+betaRole+"/field-masks", admin, ""), http.StatusNotFound, "")
	want(t, s.do(http.MethodPut, alphaHost, "/roles/"+betaRole+"/field-masks", admin, maskBody(true)), http.StatusNotFound, "")
	want(t, s.do(http.MethodPut, alphaHost, "/roles/00000000-0000-0000-0000-000000000000/field-masks", admin, maskBody(true)), http.StatusNotFound, "")

	want(t, s.do(http.MethodPut, alphaHost, path, admin, `{"items":[{"resource":"stu.students","field":"phone","visible":true}]}`), http.StatusBadRequest, "validation_failed")
	dup := fmt.Sprintf(`{"items":[{"resource":%q,"field":%q,"visible":true},{"resource":%q,"field":%q,"visible":false}]}`, addrRes, addrField, addrRes, addrField)
	want(t, s.do(http.MethodPut, alphaHost, path, admin, dup), http.StatusBadRequest, "validation_failed")

	// Nothing was stored by the refused calls, and the other institute's rows are invisible to this one (RLS).
	want(t, s.do(http.MethodPut, alphaHost, path, admin, maskBody(true)), http.StatusOK, "")
	var all, own int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_field_masks`).Scan(&all); err != nil || all != 1 {
		t.Fatalf("rows = %d, %v", all, err)
	}
	tx, err := s.app.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if _, err := tx.Exec(bg, `SELECT set_config('app.tenant_id', $1, true)`, s.tenant["beta"]); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(bg, `SELECT count(*) FROM role_field_masks`).Scan(&own); err != nil || own != 0 {
		t.Fatalf("beta sees %d alpha rows, %v", own, err)
	}
	// And beta cannot write a row for alpha's role.
	if _, err := tx.Exec(bg, `INSERT INTO role_field_masks (tenant_id, role_id, resource, field, visible) VALUES ($1, $2::uuid, 'x', 'y', true)`, s.tenant["beta"], adminRole.ID); err == nil {
		t.Fatal("cross-tenant role reference accepted")
	}
}
