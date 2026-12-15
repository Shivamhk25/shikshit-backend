package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
)

// TestTransportFeeRatesNameARealRouteOrStop (A-32 f). With the transport module a route or stop rate must point at a
// live route or stop of the school by id, and shows its name; another institute's route, a deleted one or none at all
// is refused; the route or stop cannot be deleted while a rate uses it (409 in_use). Without the module the id is
// refused and the free text is required, as before. unlinked=true lists the rates still named in text.
func TestTransportFeeRatesNameARealRouteOrStop(t *testing.T) {
	s := newAccessStack(t)
	acct, tm := s.signIn(t, "acct").AccessToken, s.transportUser(t, "tman", "transport_manager")
	mk := func(path, body string) string {
		t.Helper()
		r := s.call("POST", path, tm, body)
		if r.Code != http.StatusCreated {
			t.Fatalf("setup %s = %d %s", path, r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	route := mk("/transport-routes", `{"code":"R1","name":"North loop","runs":"both","origin":"a","destination":"b","distanceMeters":1000,"estimatedMinutes":20}`)
	stop := mk("/transport-stops", `{"code":"S1","name":"Gandhi Chowk"}`)
	rate := func(code, appliesTo, extra string) string {
		return fmt.Sprintf(`{"code":%q,"chargeType":"fixed","transportType":"bus","amount":120000,"billingFrequency":"monthly","appliesTo":%q,"effectiveFrom":"2026-04-01"%s}`, code, appliesTo, extra)
	}
	type out struct {
		ID                                    string
		AppliesToRef, RouteID, RouteName      *string
		StopID, StopCode, StopName, RouteCode *string
	}
	is := func(p *string, want string) bool { return p != nil && *p == want }

	// module on: the id is the reference and the name comes from the route or stop; text alone is not enough
	r := s.call("POST", "/transport-fees", acct, rate("F1", "route", `,"routeId":"`+route+`","appliesToRef":"typed text"`))
	f1 := decode[out](t, r)
	if r.Code != http.StatusCreated || !is(f1.RouteID, route) || !is(f1.RouteCode, "R1") || !is(f1.RouteName, "North loop") || !is(f1.AppliesToRef, "North loop") || f1.StopID != nil {
		t.Fatalf("route rate = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/transport-fees", acct, rate("F2", "stop", `,"stopId":"`+stop+`","routeId":"`+route+`"`))
	f2 := decode[out](t, r)
	if r.Code != http.StatusCreated || !is(f2.StopID, stop) || !is(f2.StopCode, "S1") || !is(f2.StopName, "Gandhi Chowk") || f2.RouteID != nil {
		t.Fatalf("stop rate (route ignored) = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/transport-routes/"+route, tm, `{"code":"R1","name":"North loop (new)","runs":"both","origin":"a","destination":"b","distanceMeters":1000,"estimatedMinutes":20}`); r.Code != http.StatusOK {
		t.Fatalf("rename route = %d %s", r.Code, r.Body)
	}
	if got := decode[out](t, s.call("GET", "/transport-fees/"+f1.ID, acct, "")); !is(got.AppliesToRef, "North loop (new)") {
		t.Errorf("after renaming the route the rate shows %v, want the new name", got.AppliesToRef)
	}
	rival := s.rivalInstitute(t)
	var rivalRoute string
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes)
		VALUES ($1, 'R9', 'Rival', 'both', 'a', 'b', 1000, 10) RETURNING id::text`, rival).Scan(&rivalRoute); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"text only":               {rate("F3", "route", `,"appliesToRef":"North loop"`), "routeId"},
		"another institute route": {rate("F3", "route", `,"routeId":"`+rivalRoute+`"`), "not_found"},
		"a stop id for a route":   {rate("F3", "route", `,"stopId":"`+stop+`"`), "routeId"},
		"stop with no stop":       {rate("F3", "stop", ""), "stopId"},
	} {
		r := s.call("POST", "/transport-fees", acct, c[0])
		wantCode(t, name, r, r.Body.String(), http.StatusBadRequest, c[1])
	}

	// in use: neither the route nor the stop can be deleted; once the rate moves to all students they can
	for _, p := range []string{"/transport-routes/" + route, "/transport-stops/" + stop} {
		r := s.call("DELETE", p, tm, "")
		wantCode(t, "delete "+p+" used by a rate", r, r.Body.String(), http.StatusConflict, "in_use")
	}
	if r := s.call("PUT", "/transport-fees/"+f2.ID, acct, rate("F2", "all", `,"stopId":"`+stop+`"`)); r.Code != http.StatusOK || decode[out](t, r).StopID != nil {
		t.Fatalf("move the stop rate to all = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/transport-stops/"+stop, tm, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete a stop no rate uses = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/transport-fees", acct, rate("F4", "stop", `,"stopId":"`+stop+`"`))
	wantCode(t, "a deleted stop", r, r.Body.String(), http.StatusBadRequest, "not_found")

	// a rate written while the module was off keeps its text and is listed as unlinked
	if _, err := s.adm.Exec(bg, `INSERT INTO transport_fee_rates (tenant_id, code, charge_type, transport_type, amount, billing_frequency, applies_to, applies_to_ref, effective_from)
		VALUES ($1, 'OLD', 'fixed', 'bus', 100000, 'monthly', 'route', 'South loop', '2026-04-01')`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	if n := s.listTotal(t, "/transport-fees?unlinked=true", acct); n != 1 {
		t.Errorf("unlinked rates = %d, want 1", n)
	}
	if n := s.listTotal(t, "/transport-fees?unlinked=false", acct); n != 2 {
		t.Errorf("other rates = %d, want 2", n)
	}

	// module off: text as before; an id is refused
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'trn'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	r = s.call("POST", "/transport-fees", acct, rate("F5", "route", `,"appliesToRef":" East loop "`))
	if x := decode[out](t, r); r.Code != http.StatusCreated || !is(x.AppliesToRef, "East loop") || x.RouteID != nil {
		t.Errorf("module off, named route = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/transport-fees", acct, rate("F6", "route", `,"routeId":"`+route+`"`))
	wantCode(t, "module off, a route id", r, r.Body.String(), http.StatusBadRequest, "module_off")
	r = s.call("POST", "/transport-fees", acct, rate("F6", "stop", ""))
	wantCode(t, "module off, no name", r, r.Body.String(), http.StatusBadRequest, "appliesToRef")
}
