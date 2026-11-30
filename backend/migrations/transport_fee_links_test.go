package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
	"github.com/Shivamhk25/shikshit-backend/backend/migrations"
)

// TestTransportFeeRatesAreLinkedToRoutesAndStops (000094, A-32 f): in an institute with the transport module, a route
// or stop rate whose text is a route's (stop's) code, or the name of exactly one, points at it afterwards; an unknown
// or ambiguous text, a deleted rate and an institute without the module keep the text. Nothing that billing reads
// changes, and the down migration gives linked rates their route's or stop's name back.
func TestTransportFeeRatesAreLinkedToRoutesAndStops(t *testing.T) {
	d := dbtest.New(t)
	conn := d.Admin(t)
	run := func(name string) {
		t.Helper()
		b, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(bg, string(b)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	run("000094_transport_fee_route_links.down.sql") // back to text-only rates

	on, off := newTenant(t, conn, "alpha"), newTenant(t, conn, "bravo")
	admin(t, conn, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'trn'), ($2, 'fee')`, on, off)
	place := func(tenant, table, code, name string, deleted bool) string {
		t.Helper()
		sql := `INSERT INTO transport_stops (tenant_id, code, name, deleted_at) VALUES ($1, $2, $3, CASE WHEN $4 THEN now() END) RETURNING id::text`
		if table == "transport_routes" {
			sql = `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes, deleted_at)
				VALUES ($1, $2, $3, 'both', 'a', 'b', 1000, 10, CASE WHEN $4 THEN now() END) RETURNING id::text`
		}
		return mustScan[string](t, conn.QueryRow(bg, sql, tenant, code, name, deleted))
	}
	r1 := place(on, "transport_routes", "R1", "North loop", false)
	r2 := place(on, "transport_routes", "R2", "South loop", false)
	place(on, "transport_routes", "R3", "Twin", false)
	place(on, "transport_routes", "R4", "Twin", false)
	place(on, "transport_routes", "R5", "Old loop", true)
	s1 := place(on, "transport_stops", "S1", "Gandhi Chowk", false)
	place(off, "transport_routes", "R1", "North loop", false)
	rate := func(tenant, code, appliesTo, ref string, deleted bool) {
		t.Helper()
		admin(t, conn, `INSERT INTO transport_fee_rates (tenant_id, code, charge_type, transport_type, amount, billing_frequency, applies_to, applies_to_ref, effective_from, deleted_at)
			VALUES ($1, $2, 'fixed', 'bus', 150000, 'monthly', $3, NULLIF($4, ''), '2026-04-01', CASE WHEN $5 THEN now() END)`, tenant, code, appliesTo, ref, deleted)
	}
	rate(on, "BYCODE", "route", " r1 ", false)
	rate(on, "BYNAME", "route", "south LOOP", false)
	rate(on, "TWIN", "route", "Twin", false)        // two routes have this name
	rate(on, "GONE", "route", "Old loop", false)    // the route was deleted
	rate(on, "NOPE", "route", "Hill road", false)   // no such route
	rate(on, "DELETED", "route", "R1", true)        // a deleted rate keeps its text
	rate(on, "STOP", "stop", "gandhi chowk", false) // a stop, by name
	rate(on, "ALL", "all", "", false)
	rate(off, "OFF", "route", "R1", false) // no transport module
	billing := func() string {
		return mustScan[string](t, conn.QueryRow(bg, `SELECT string_agg(concat_ws('|', tenant_id, code, charge_type, transport_type, amount, billing_frequency, applies_to, effective_from, effective_until, status, deleted_at), ',' ORDER BY tenant_id, code) FROM transport_fee_rates`))
	}
	before := billing()

	run("000094_transport_fee_route_links.up.sql")
	if after := billing(); after != before {
		t.Errorf("billing fields changed:\n%s\n%s", before, after)
	}
	type link struct{ route, stop, ref string }
	got := map[string]link{}
	rows, err := conn.Query(bg, `SELECT code, COALESCE(route_id::text, ''), COALESCE(stop_id::text, ''), COALESCE(applies_to_ref, '') FROM transport_fee_rates`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var code string
		var l link
		if err := rows.Scan(&code, &l.route, &l.stop, &l.ref); err != nil {
			t.Fatal(err)
		}
		got[code] = l
	}
	rows.Close()
	for code, want := range map[string]link{
		"BYCODE": {route: r1}, "BYNAME": {route: r2}, "STOP": {stop: s1}, "ALL": {},
		"TWIN": {ref: "Twin"}, "GONE": {ref: "Old loop"}, "NOPE": {ref: "Hill road"}, "DELETED": {ref: "R1"}, "OFF": {ref: "R1"},
	} {
		if got[code] != want {
			t.Errorf("%s = %+v, want %+v", code, got[code], want)
		}
	}
	// the report: what still names its route or stop in text only (the service's unlinked filter)
	if n := mustScan[int](t, conn.QueryRow(bg, `SELECT count(*) FROM transport_fee_rates WHERE tenant_id = $1 AND deleted_at IS NULL
		AND applies_to IN ('route', 'stop') AND route_id IS NULL AND stop_id IS NULL`, on)); n != 3 {
		t.Errorf("unmatched live rates = %d, want 3 (TWIN, GONE, NOPE)", n)
	}
	// a rate holds a route by id or by text, never both and never neither
	expectCode(t, conn, on, "tenant", "23514", `UPDATE transport_fee_rates SET applies_to_ref = 'x' WHERE code = 'BYCODE'`)
	expectCode(t, conn, on, "tenant", "23514", `UPDATE transport_fee_rates SET route_id = NULL WHERE code = 'BYCODE'`)
	expectCode(t, conn, on, "tenant", "23514", `UPDATE transport_fee_rates SET applies_to = 'all' WHERE code = 'BYCODE'`)
	// a route of another institute cannot be named (composite tenant key)
	other := mustScan[string](t, conn.QueryRow(bg, `SELECT id::text FROM transport_routes WHERE tenant_id = $1`, off))
	expectCode(t, conn, on, "tenant", "23503", `UPDATE transport_fee_rates SET route_id = $1::uuid WHERE code = 'BYCODE'`, other)

	run("000094_transport_fee_route_links.down.sql")
	if n := mustScan[string](t, conn.QueryRow(bg, `SELECT string_agg(applies_to_ref, ',' ORDER BY code) FROM transport_fee_rates WHERE code IN ('BYCODE', 'BYNAME', 'STOP')`)); n != "North loop,South loop,Gandhi Chowk" {
		t.Errorf("down: linked rates got back %q", n)
	}
	run("000094_transport_fee_route_links.up.sql")
}
