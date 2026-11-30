package transportvehicles_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/transportvehicles"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

var bg = context.Background()

// day returns the India date n days from now, as YYYY-MM-DD.
func day(t *testing.T, n int) *string {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	s := time.Now().In(loc).AddDate(0, 0, n).Format("2006-01-02")
	return &s
}

// provision gives each institute its default roles, as the platform does when it creates one.
func provision(t *testing.T, f modtest.Fixture, tenants ...string) {
	t.Helper()
	tx, err := f.Admin.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if _, err := tx.Exec(bg, `SELECT set_config('app.actor_tier', 'platform', true)`); err != nil {
		t.Fatal(err)
	}
	for _, id := range tenants {
		if _, err := tx.Exec(bg, `SELECT provision_tenant_roles($1)`, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(bg); err != nil {
		t.Fatal(err)
	}
}

// The read model judges the documents by the one that expires first: expired after its date, expiring soon from 30
// days before it, valid otherwise, null with no date; the documentStatus filter uses the same rule.
func TestDocumentStatusFollowsTheEarliestExpiry(t *testing.T) {
	f := modtest.New(t)
	svc := transportvehicles.Service{DB: f.App}
	ctx := modtest.In(f.Alpha)
	mk := func(code, plate string, set func(*transportvehicles.Input)) *string {
		t.Helper()
		in := bus(code, plate)
		set(&in)
		v, err := svc.Create(ctx, f.Actor, in)
		if err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		return v.DocumentStatus
	}
	cases := []struct {
		code, plate string
		set         func(*transportvehicles.Input)
		want        string
	}{
		{"NONE", "MH 01 AA 1", func(*transportvehicles.Input) {}, ""},
		{"VALID", "MH 01 AA 2", func(in *transportvehicles.Input) { in.InsuranceExpiresOn = day(t, 31) }, "valid"},
		{"SOON30", "MH 01 AA 3", func(in *transportvehicles.Input) { in.PermitExpiresOn = day(t, 30) }, "expiring_soon"},
		{"TODAY", "MH 01 AA 4", func(in *transportvehicles.Input) { in.PucExpiresOn = day(t, 0) }, "expiring_soon"},
		{"GONE", "MH 01 AA 5", func(in *transportvehicles.Input) {
			in.FitnessExpiresOn, in.InsuranceExpiresOn = day(t, -1), day(t, 200)
		}, "expired"},
	}
	for _, c := range cases {
		got := mk(c.code, c.plate, c.set)
		if (c.want == "" && got != nil) || (c.want != "" && (got == nil || *got != c.want)) {
			t.Errorf("%s: documentStatus = %v, want %q", c.code, got, c.want)
		}
	}
	for status, want := range map[string]int{"valid": 1, "expiring_soon": 2, "expired": 1} {
		page, err := svc.List(ctx, crud.ListQuery{Page: 1, Size: 50, OrderBy: "lower(code)"}, transportvehicles.Filter{DocumentStatus: status})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != want {
			t.Errorf("filter %s = %d, want %d", status, page.Total, want)
		}
	}
	var fe crud.FieldErrors
	in := bus("BAD", "MH 01 AA 6")
	bad := "2026-02-30"
	in.PucExpiresOn = &bad
	if _, err := svc.Create(ctx, f.Actor, in); !errors.As(err, &fe) || fe[0].Field != "pucExpiresOn" {
		t.Errorf("an impossible date = %v", err)
	}
}

// Reminders go to the active Transport managers of institutes with the transport module, 30 days before, 7 days
// before and on the day, once each; a renewed document (new date) is reminded again; vehicles out of use, other roles,
// other institutes and institutes without the module get nothing.
func TestExpiryRemindersReachTheTransportManagersOnceEach(t *testing.T) {
	f := modtest.New(t)
	svc := transportvehicles.Service{DB: f.App}
	ctx := modtest.In(f.Alpha)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.Admin.Exec(bg, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	provision(t, f, f.Alpha.ID, f.Bravo.ID)
	exec(`INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'trn')`, f.Alpha.ID) // bravo has no transport module
	tm := person(t, f, f.Alpha.ID, "tman", "transport_manager", "active")
	away := person(t, f, f.Alpha.ID, "tman2", "transport_manager", "disabled")
	acct := person(t, f, f.Alpha.ID, "acct", "accountant", "active")
	prin := person(t, f, f.Alpha.ID, "prin", "principal", "active")
	bravoTM := person(t, f, f.Bravo.ID, "btman", "transport_manager", "active")
	count := func(user string) int { return reminders(t, f, user) }
	run := func(now time.Time) int { return remind(t, f, now) }
	in := bus("BUS-01", "MH 12 AB 1234")
	in.InsuranceExpiresOn = day(t, 30)
	in.FitnessExpiresOn = day(t, 100) // never due in this test
	v, err := svc.Create(ctx, f.Actor, in)
	if err != nil {
		t.Fatal(err)
	}
	off := bus("BUS-02", "MH 12 AB 1235")
	off.InsuranceExpiresOn, off.Status = day(t, 30), "inactive"
	if _, err := svc.Create(ctx, f.Actor, off); err != nil {
		t.Fatal(err)
	}
	bravoBus := bus("BUS-01", "MH 12 AB 1234")
	bravoBus.InsuranceExpiresOn = day(t, 30)
	if _, err := svc.Create(modtest.In(f.Bravo), f.Actor, bravoBus); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if n := run(now); n != 1 {
		t.Fatalf("30 days before: sent %d, want 1", n)
	}
	if n := run(now.Add(time.Minute)); n != 0 || count(tm) != 1 {
		t.Fatalf("a second pass the same day sent %d (manager has %d), want once", n, count(tm))
	}
	if n := run(now.AddDate(0, 0, 10)); n != 0 {
		t.Errorf("20 days before: sent %d, want 0 (30-day reminder already sent)", n)
	}
	if n := run(now.AddDate(0, 0, 23)); n != 1 {
		t.Errorf("7 days before: sent %d, want 1", n)
	}
	if n := run(now.AddDate(0, 0, 30)); n != 1 {
		t.Errorf("on the day: sent %d, want 1", n)
	}
	if n := run(now.AddDate(0, 0, 31)); n != 0 {
		t.Errorf("after the day: sent %d, want 0", n)
	}
	if count(tm) != 3 || count(away) != 0 || count(acct) != 0 || count(prin) != 0 || count(bravoTM) != 0 {
		t.Errorf("notifications: manager %d (want 3), disabled manager %d, accountant %d, principal %d, other institute %d (want 0)", count(tm), count(away), count(acct), count(prin), count(bravoTM))
	}
	var title string
	if err := f.Admin.QueryRow(bg, `SELECT title FROM notifications WHERE user_id = $1 ORDER BY created_at, title LIMIT 1`, tm).Scan(&title); err != nil || title != "Insurance of BUS-01 expires in 30 days" {
		t.Errorf("first title = %q, %v", title, err)
	}

	// renewed: a new date is reminded again from its own 30-day mark
	in.InsuranceExpiresOn = day(t, 395) // 25 days left on the run below
	if _, err := svc.Update(ctx, f.Actor, v.ID, in); err != nil {
		t.Fatal(err)
	}
	if n := run(now.AddDate(0, 0, 370)); n != 1 {
		t.Errorf("renewed insurance, 30 days before the new date: sent %d, want 1", n)
	}
}

// person adds a user with the given status holding the institute's role made from the template.
func person(t *testing.T, f modtest.Fixture, tenant, name, role, status string) string {
	t.Helper()
	var id string
	if err := f.Admin.QueryRow(bg, `INSERT INTO users (tenant_id, username, display_name, status) VALUES ($1, $2::text, $2::text, $3) RETURNING id::text`, tenant, name, status).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Admin.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND template_code = $3`, tenant, id, role); err != nil {
		t.Fatal(err)
	}
	return id
}

// reminders counts the vehicle document reminders a user has received.
func reminders(t *testing.T, f modtest.Fixture, user string) int {
	t.Helper()
	var n int
	if err := f.Admin.QueryRow(bg, `SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = $2`, user, transportvehicles.KindDocumentExpiry).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// remind runs the reminder pass as of now and returns how many reminders it sent.
func remind(t *testing.T, f modtest.Fixture, now time.Time) int {
	t.Helper()
	n, err := transportvehicles.SendExpiryReminders(bg, f.App, now)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A-42 (a): with no active Transport manager the active Principals are reminded instead, on the same schedule and
// once each; with neither nothing is sent or marked sent. A Transport manager added later gets only the stages not
// yet sent, and from then on the Principals hear nothing.
func TestExpiryRemindersFallBackToThePrincipal(t *testing.T) {
	f := modtest.New(t)
	ctx := modtest.In(f.Alpha)
	provision(t, f, f.Alpha.ID)
	if _, err := f.Admin.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'trn')`, f.Alpha.ID); err != nil {
		t.Fatal(err)
	}
	in := bus("BUS-01", "MH 12 AB 1234")
	in.PermitExpiresOn, in.InsuranceExpiresOn = day(t, 5), day(t, 20) // the 7-day and the 30-day stage are due today
	if _, err := (transportvehicles.Service{DB: f.App}).Create(ctx, f.Actor, in); err != nil {
		t.Fatal(err)
	}
	person(t, f, f.Alpha.ID, "oldprin", "principal", "disabled")
	if n := remind(t, f, time.Now()); n != 0 {
		t.Fatalf("no manager, no active principal: sent %d, want 0", n)
	}

	prin := person(t, f, f.Alpha.ID, "prin", "principal", "active")
	if n := remind(t, f, time.Now()); n != 2 || reminders(t, f, prin) != 2 {
		t.Fatalf("principal only: sent %d (principal has %d), want 2", n, reminders(t, f, prin))
	}
	if n := remind(t, f, time.Now().Add(time.Minute)); n != 0 || reminders(t, f, prin) != 2 {
		t.Fatalf("second pass: sent %d (principal has %d), want once each", n, reminders(t, f, prin))
	}

	tm := person(t, f, f.Alpha.ID, "tman", "transport_manager", "active")
	if n := remind(t, f, time.Now().Add(2*time.Minute)); n != 0 || reminders(t, f, tm) != 0 {
		t.Fatalf("manager added: sent %d (manager has %d), want 0: those stages went to the principal", n, reminders(t, f, tm))
	}
	if n := remind(t, f, time.Now().AddDate(0, 0, 5)); n != 1 || reminders(t, f, tm) != 1 || reminders(t, f, prin) != 2 {
		t.Errorf("permit day: sent %d, manager %d (want 1), principal %d (want 2)", n, reminders(t, f, tm), reminders(t, f, prin))
	}
}

// Without a Transport manager nothing is sent and nothing is marked sent, so a manager added later still hears.
func TestExpiryRemindersWaitForATransportManager(t *testing.T) {
	f := modtest.New(t)
	ctx := modtest.In(f.Alpha)
	provision(t, f, f.Alpha.ID)
	if _, err := f.Admin.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'trn')`, f.Alpha.ID); err != nil {
		t.Fatal(err)
	}
	in := bus("BUS-01", "MH 12 AB 1234")
	in.PermitExpiresOn = day(t, 5)
	if _, err := (transportvehicles.Service{DB: f.App}).Create(ctx, f.Actor, in); err != nil {
		t.Fatal(err)
	}
	if n, err := transportvehicles.SendExpiryReminders(bg, f.App, time.Now()); err != nil || n != 0 {
		t.Fatalf("no manager: sent %d, %v", n, err)
	}
	if _, err := f.Admin.Exec(bg, `INSERT INTO user_roles (tenant_id, user_id, role_id) SELECT $1, $2, id FROM roles WHERE tenant_id = $1 AND template_code = 'transport_manager'`, f.Alpha.ID, f.Actor.UserID); err != nil {
		t.Fatal(err)
	}
	if n, err := transportvehicles.SendExpiryReminders(bg, f.App, time.Now()); err != nil || n != 1 {
		t.Fatalf("manager added: sent %d, %v, want the 7-day reminder", n, err)
	}
}
