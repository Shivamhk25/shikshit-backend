package apiv1_test

import (
	"net/http"
	"testing"
)

// TestGainingTransportLinksTheNamedFeeRates (A-42 d). When an institute gains the transport module, its route and stop
// fee rates named in text point at the route or stop with the matching of the A-32 backfill (code, else the one route
// with that name), in the same request, and each link is in the school's audit trail. Unmatched rates keep their
// text; another institute is untouched; saving the modules again without a change links nothing. Losing the module
// keeps the links; gaining it again links what now matches and leaves the linked rates as they are.
func TestGainingTransportLinksTheNamedFeeRates(t *testing.T) {
	s := newUsersStack(t)
	tok := s.platformToken(t)
	alpha, beta := s.tenant["alpha"], s.tenant["beta"]
	setModules := func(body string) {
		t.Helper()
		want(t, s.do(http.MethodPut, console, "/platform/institutes/"+alpha+"/modules", tok, body), http.StatusOK, "")
	}
	scan := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := s.adm.QueryRow(bg, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return v
	}
	place := func(tenant, table, code, name string, deleted bool) string {
		t.Helper()
		sql := `INSERT INTO transport_stops (tenant_id, code, name, deleted_at) VALUES ($1, $2, $3, CASE WHEN $4 THEN now() END) RETURNING id::text`
		if table == "routes" {
			sql = `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes, deleted_at)
				VALUES ($1, $2, $3, 'both', 'a', 'b', 1000, 10, CASE WHEN $4 THEN now() END) RETURNING id::text`
		}
		return scan(sql, tenant, code, name, deleted)
	}
	rate := func(tenant, code, appliesTo, ref string, deleted bool) {
		t.Helper()
		if _, err := s.adm.Exec(bg, `INSERT INTO transport_fee_rates (tenant_id, code, charge_type, transport_type, amount, billing_frequency, applies_to, applies_to_ref, effective_from, deleted_at)
			VALUES ($1, $2, 'fixed', 'bus', 150000, 'monthly', $3, NULLIF($4, ''), '2026-04-01', CASE WHEN $5 THEN now() END)`, tenant, code, appliesTo, ref, deleted); err != nil {
			t.Fatal(err)
		}
	}
	type link struct{ route, stop, ref string }
	links := func(tenant string) map[string]link {
		t.Helper()
		rows, err := s.adm.Query(bg, `SELECT code, COALESCE(route_id::text, ''), COALESCE(stop_id::text, ''), COALESCE(applies_to_ref, '') FROM transport_fee_rates WHERE tenant_id = $1`, tenant)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]link{}
		for rows.Next() {
			var code string
			var l link
			if err := rows.Scan(&code, &l.route, &l.stop, &l.ref); err != nil {
				t.Fatal(err)
			}
			out[code] = l
		}
		return out
	}
	check := func(when string, tenant string, wantLinks map[string]link) {
		t.Helper()
		got := links(tenant)
		for code, w := range wantLinks {
			if got[code] != w {
				t.Errorf("%s: %s = %+v, want %+v", when, code, got[code], w)
			}
		}
	}

	setModules(`{"modules":["iam","fee"]}`) // a school with fees and no transport module
	r1 := place(alpha, "routes", "R1", "North loop", false)
	r2 := place(alpha, "routes", "R2", "South loop", false)
	place(alpha, "routes", "R3", "Twin", false)
	place(alpha, "routes", "R4", "Twin", false)
	place(alpha, "routes", "R5", "Old loop", true)
	s1 := place(alpha, "stops", "S1", "Gandhi Chowk", false)
	place(beta, "routes", "R1", "North loop", false)
	rate(alpha, "BYCODE", "route", " r1 ", false)
	rate(alpha, "BYNAME", "route", "south LOOP", false)
	rate(alpha, "TWIN", "route", "Twin", false)        // two routes have this name
	rate(alpha, "GONE", "route", "Old loop", false)    // the route was deleted
	rate(alpha, "NOPE", "route", "Hill road", false)   // no such route
	rate(alpha, "DELETED", "route", "R1", true)        // a deleted rate keeps its text
	rate(alpha, "STOP", "stop", "gandhi chowk", false) // a stop, by name
	rate(alpha, "ALL", "all", "", false)
	rate(beta, "BETA", "route", "R1", false) // another institute, without the module
	unmatched := map[string]link{"TWIN": {ref: "Twin"}, "GONE": {ref: "Old loop"}, "NOPE": {ref: "Hill road"}, "DELETED": {ref: "R1"}, "ALL": {}}

	setModules(`{"modules":["iam","fee","trn"]}`)
	check("gained", alpha, map[string]link{"BYCODE": {route: r1}, "BYNAME": {route: r2}, "STOP": {stop: s1}})
	check("gained", alpha, unmatched)
	check("gained", beta, map[string]link{"BETA": {ref: "R1"}})
	if n := scan(`SELECT count(*)::text FROM audit_log WHERE tenant_id = $1 AND action = 'transport_fees.link' AND actor_type = 'platform_user'`, alpha); n != "3" {
		t.Errorf("audit entries for the links = %s, want 3", n)
	}
	// only gaining the module links: a route added later and the same modules saved again leave NOPE to the school
	r6 := place(alpha, "routes", "R6", "Hill road", false)
	setModules(`{"modules":["iam","fee","trn"]}`)
	check("saved again", alpha, map[string]link{"NOPE": {ref: "Hill road"}})
	if n := scan(`SELECT count(*)::text FROM audit_log WHERE tenant_id = $1 AND action = 'transport_fees.link'`, alpha); n != "3" {
		t.Errorf("audit entries after saving the same modules = %s, want 3", n)
	}

	// losing the module keeps the links; a rate named in text meanwhile is linked when it comes back
	setModules(`{"modules":["iam","fee"]}`)
	check("lost", alpha, map[string]link{"BYCODE": {route: r1}, "BYNAME": {route: r2}, "STOP": {stop: s1}})
	rate(alpha, "LATER", "route", "R2", false)
	setModules(`{"modules":["iam","fee","trn"]}`)
	check("regained", alpha, map[string]link{"BYCODE": {route: r1}, "BYNAME": {route: r2}, "STOP": {stop: s1}, "LATER": {route: r2}, "NOPE": {route: r6}})
	delete(unmatched, "NOPE")
	check("regained", alpha, unmatched)
	if n := scan(`SELECT count(*)::text FROM audit_log WHERE tenant_id = $1 AND action = 'transport_fees.link'`, alpha); n != "5" {
		t.Errorf("audit entries after regaining = %s, want 5 (LATER and NOPE added)", n)
	}
}
