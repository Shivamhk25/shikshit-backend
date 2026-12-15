package onlineregistrations_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/classes"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/years"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/adm/onlineregistrations"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Run(m)) }

func ptr[T any](v T) *T { return &v }

type world struct {
	f                     modtest.Fixture
	class, year           string
	otherClass, otherYear string
}

func setup(t *testing.T) world {
	t.Helper()
	f := modtest.New(t)
	a, b := modtest.In(f.Alpha), modtest.In(f.Bravo)
	now := time.Now().UTC()
	start, end := now.AddDate(0, -2, 0).Format("2006-01-02"), now.AddDate(0, 10, 0).Format("2006-01-02")
	y, err := years.Service{DB: f.App}.Create(a, f.Actor, years.Input{Code: "Y", Name: "2026-27", StartDate: start, EndDate: end})
	if err != nil {
		t.Fatal(err)
	}
	c, err := classes.Service{DB: f.App}.Create(a, f.Actor, classes.Input{Code: "V", Name: "Class 5"})
	if err != nil {
		t.Fatal(err)
	}
	oy, err := years.Service{DB: f.App}.Create(b, f.Actor, years.Input{Code: "Y", Name: "Other", StartDate: start, EndDate: end})
	if err != nil {
		t.Fatal(err)
	}
	oc, err := classes.Service{DB: f.App}.Create(b, f.Actor, classes.Input{Code: "V", Name: "Class 5"})
	if err != nil {
		t.Fatal(err)
	}
	return world{f: f, class: c.ID, year: y.ID, otherClass: oc.ID, otherYear: oy.ID}
}

func (w world) in() onlineregistrations.Input {
	return onlineregistrations.Input{FirstName: "Asha", LastName: ptr("Rao"), DateOfBirth: "2018-06-01", GuardianName: "Meera Rao",
		GuardianPhone: "+91 98765 43210", ClassID: w.class, YearID: w.year, ConsentGiven: true}
}

func fieldErr(t *testing.T, name string, err error, field string) {
	t.Helper()
	var fe crud.FieldErrors
	if !errors.As(err, &fe) {
		t.Errorf("%s: want field errors, got %v", name, err)
		return
	}
	for _, e := range fe {
		if e.Field == field {
			return
		}
	}
	t.Errorf("%s: no error on %q: %v", name, field, fe)
}

func TestSubmitValidatesAndRecordsConsent(t *testing.T) {
	w := setup(t)
	a := modtest.In(w.f.Alpha)
	svc := onlineregistrations.Service{DB: w.f.App}
	g, err := svc.Submit(a, w.f.Actor, w.in())
	if err != nil {
		t.Fatal(err)
	}
	if g.Reference != "OLR-000001" || g.Status != "submitted" || g.FullName != "Asha Rao" || g.ClassName != "Class 5" || g.YearName != "2026-27" || !g.ConsentGiven {
		t.Fatalf("%+v", g)
	}
	if g2, _ := svc.Submit(a, w.f.Actor, w.in()); g2.Reference != "OLR-000002" {
		t.Errorf("second reference = %q", g2.Reference)
	}
	for name, c := range map[string]struct {
		mut   func(*onlineregistrations.Input)
		field string
	}{
		"no consent":    {func(i *onlineregistrations.Input) { i.ConsentGiven = false }, "consentGiven"},
		"no first name": {func(i *onlineregistrations.Input) { i.FirstName = " " }, "firstName"},
		"no guardian":   {func(i *onlineregistrations.Input) { i.GuardianName = "" }, "guardianName"},
		"bad phone":     {func(i *onlineregistrations.Input) { i.GuardianPhone = "abc" }, "guardianPhone"},
		"future dob":    {func(i *onlineregistrations.Input) { i.DateOfBirth = time.Now().AddDate(0, 0, 2).Format("2006-01-02") }, "dateOfBirth"},
		"too old":       {func(i *onlineregistrations.Input) { i.DateOfBirth = "1980-01-01" }, "dateOfBirth"},
		"bad gender":    {func(i *onlineregistrations.Input) { i.Gender = ptr("robot") }, "gender"},
		"no class":      {func(i *onlineregistrations.Input) { i.ClassID = "" }, "classId"},
		"other's class": {func(i *onlineregistrations.Input) { i.ClassID = w.otherClass }, "classId"},
		"other's year":  {func(i *onlineregistrations.Input) { i.YearID = w.otherYear }, "yearId"},
		"long guardian": {func(i *onlineregistrations.Input) { i.GuardianName = strings.Repeat("a", 151) }, "guardianName"},
		"unknown class": {func(i *onlineregistrations.Input) { i.ClassID = "00000000-0000-0000-0000-000000000001" }, "classId"},
	} {
		in := w.in()
		c.mut(&in)
		_, err := svc.Submit(a, w.f.Actor, in)
		fieldErr(t, name, err, c.field)
	}
	// the database refuses a row without consent even when the service is bypassed
	if _, err := w.f.Admin.Exec(context.Background(), `INSERT INTO online_registrations (tenant_id, first_name, date_of_birth, guardian_name, guardian_phone, class_id, year_id, consent_given, consent_at)
		VALUES ($1, 'X', '2018-01-01', 'G', '9000000000', $2, $3, false, now())`, w.f.Alpha.ID, w.class, w.year); err == nil {
		t.Error("a row without consent was accepted")
	}
}

func TestStatusChangeIsAuditedWithoutPersonalData(t *testing.T) {
	w := setup(t)
	a := modtest.In(w.f.Alpha)
	svc := onlineregistrations.Service{DB: w.f.App}
	g, _ := svc.Submit(a, w.f.Actor, w.in())
	got, err := svc.SetStatus(a, w.f.Actor, g.ID, " Under_Review ")
	if err != nil || got.Status != "under_review" {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = svc.SetStatus(a, w.f.Actor, g.ID, "gone")
	fieldErr(t, "bad status", err, "status")
	if _, err := svc.SetStatus(a, w.f.Actor, "00000000-0000-0000-0000-000000000001", "accepted"); !errors.Is(err, resource.ErrNotFound) {
		t.Errorf("unknown id = %v", err)
	}
	if n := w.f.AuditCount(t, "online_registrations.status"); n != 1 {
		t.Errorf("status audit rows = %d, want 1 (a refused change leaves none)", n)
	}
	var rows string
	if err := w.f.Admin.QueryRow(context.Background(), `SELECT string_agg(coalesce(before::text, '') || coalesce(after::text, ''), ' ') FROM audit_log WHERE resource_type = 'online_registration'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	for _, pii := range []string{"Asha", "Rao", "Meera", "98765", "2018-06-01"} {
		if strings.Contains(rows, pii) {
			t.Errorf("audit rows contain %q: %s", pii, rows)
		}
	}
	if !strings.Contains(rows, `"status": "under_review"`) || !strings.Contains(rows, `"status": "submitted"`) {
		t.Errorf("audit lacks old and new status: %s", rows)
	}
}

func TestReadsAreAuditedFilteredAndIsolated(t *testing.T) {
	w := setup(t)
	a, b := modtest.In(w.f.Alpha), modtest.In(w.f.Bravo)
	svc := onlineregistrations.Service{DB: w.f.App}
	g, _ := svc.Submit(a, w.f.Actor, w.in())
	other := w.in()
	other.FirstName, other.GuardianPhone = "Ravi", "9000000001"
	o, _ := svc.Submit(a, w.f.Actor, other)
	if _, err := svc.SetStatus(a, w.f.Actor, o.ID, "accepted"); err != nil {
		t.Fatal(err)
	}
	q := crud.ListQuery{Page: 1, Size: 20, OrderBy: "submitted_at DESC"}
	list := func(f onlineregistrations.Filter, search string) int {
		q.Search = search
		p, err := svc.ListAudited(a, w.f.Actor, q, f)
		if err != nil {
			t.Fatal(err)
		}
		return int(p.Total)
	}
	for name, c := range map[string]struct {
		f      onlineregistrations.Filter
		search string
		want   int
	}{"all": {onlineregistrations.Filter{}, "", 2}, "accepted": {onlineregistrations.Filter{Status: "accepted"}, "", 1}, "search": {onlineregistrations.Filter{}, "asha", 1},
		"by ref": {onlineregistrations.Filter{}, "OLR-000002", 1}, "class": {onlineregistrations.Filter{ClassID: w.class, YearID: w.year}, "", 2}, "other class": {onlineregistrations.Filter{ClassID: w.otherClass}, "", 0}} {
		if got := list(c.f, c.search); got != c.want {
			t.Errorf("%s: total %d, want %d", name, got, c.want)
		}
	}
	if _, err := svc.View(a, w.f.Actor, g.ID); err != nil {
		t.Fatal(err)
	}
	if n := w.f.AuditCount(t, "online_registrations.list"); n != 6 {
		t.Errorf("list audit rows = %d, want 6", n)
	}
	if n := w.f.AuditCount(t, "online_registrations.view"); n != 1 {
		t.Errorf("view audit rows = %d, want 1", n)
	}
	var meta string
	_ = w.f.Admin.QueryRow(context.Background(), `SELECT string_agg(after::text, ' ') FROM audit_log WHERE action = 'online_registrations.list'`).Scan(&meta)
	if strings.Contains(meta, "asha") {
		t.Errorf("the search text was audited: %s", meta)
	}
	// another institute sees nothing and cannot read or change this one's rows
	if p, _ := svc.ListAudited(b, w.f.Actor, q, onlineregistrations.Filter{}); p.Total != 0 {
		t.Errorf("another institute lists %d rows", p.Total)
	}
	if _, err := svc.View(b, w.f.Actor, g.ID); !errors.Is(err, resource.ErrNotFound) {
		t.Errorf("another institute's view = %v", err)
	}
	if _, err := svc.SetStatus(b, w.f.Actor, g.ID, "accepted"); !errors.Is(err, resource.ErrNotFound) {
		t.Errorf("another institute's status change = %v", err)
	}
}
