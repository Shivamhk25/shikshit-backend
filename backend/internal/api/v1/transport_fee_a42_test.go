package apiv1_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestTransportFeeRatesRefuseInactiveRoutesAndStops (A-42 c). An inactive route or stop is refused on create, and on
// update when the rate moves to it or is switched from inactive to active; a rate already on a route made inactive
// later keeps it and may still be edited, active or inactive, but not switched back to active until the route is.
func TestTransportFeeRatesRefuseInactiveRoutesAndStops(t *testing.T) {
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
	routeBody := func(code, status string) string {
		return fmt.Sprintf(`{"code":%q,"name":"Loop %s","runs":"both","origin":"a","destination":"b","distanceMeters":1000,"estimatedMinutes":20,"status":%q}`, code, code, status)
	}
	r1 := mk("/transport-routes", routeBody("R1", "active"))
	r2 := mk("/transport-routes", routeBody("R2", "inactive"))
	s1 := mk("/transport-stops", `{"code":"S1","name":"Gandhi Chowk"}`)
	s2 := mk("/transport-stops", `{"code":"S2","name":"Old Market","status":"inactive"}`)
	rate := func(code, appliesTo, place, status string) string {
		field := "routeId"
		if appliesTo == "stop" {
			field = "stopId"
		}
		return fmt.Sprintf(`{"code":%q,"chargeType":"fixed","transportType":"bus","amount":120000,"billingFrequency":"monthly","appliesTo":%q,%q:%q,"effectiveFrom":"2026-04-01","status":%q}`,
			code, appliesTo, field, place, status)
	}
	refused := func(name string, method, path, body, field string) {
		t.Helper()
		r := s.call(method, path, acct, body)
		if r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != field+":inactive" {
			t.Errorf("%s = %d %s, want 400 %s:inactive", name, r.Code, r.Body, field)
		}
	}
	ok := func(name string, r interface{ Result() *http.Response }, want int) {
		t.Helper()
		if got := r.Result().StatusCode; got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}

	// create: an inactive route or stop is refused, also for a rate created inactive
	refused("create on an inactive route", "POST", "/transport-fees", rate("F0", "route", r2, "active"), "routeId")
	refused("create an inactive rate on an inactive route", "POST", "/transport-fees", rate("F0", "route", r2, "inactive"), "routeId")
	refused("create on an inactive stop", "POST", "/transport-fees", rate("F0", "stop", s2, "active"), "stopId")
	r := s.call("POST", "/transport-fees", acct, rate("F1", "route", r1, "active"))
	if r.Code != http.StatusCreated {
		t.Fatalf("create on an active route = %d %s", r.Code, r.Body)
	}
	f1 := decode[idBody](t, r).ID
	r = s.call("POST", "/transport-fees", acct, rate("F2", "stop", s1, "active"))
	if r.Code != http.StatusCreated {
		t.Fatalf("create on an active stop = %d %s", r.Code, r.Body)
	}
	f2 := decode[idBody](t, r).ID

	// update: moving to an inactive route or stop is refused, whatever the rate's status
	refused("move to an inactive route", "PUT", "/transport-fees/"+f1, rate("F1", "route", r2, "active"), "routeId")
	refused("move an inactive rate to an inactive stop", "PUT", "/transport-fees/"+f2, rate("F2", "stop", s2, "inactive"), "stopId")
	refused("a route rate becomes a stop rate on an inactive stop", "PUT", "/transport-fees/"+f1, rate("F1", "stop", s2, "inactive"), "stopId")
	ok("edit a rate on an active stop", s.call("PUT", "/transport-fees/"+f2, acct, rate("F2", "stop", s1, "active")), http.StatusOK)

	// the route is made inactive later: the rate keeps it and still shows it
	if r := s.call("PUT", "/transport-routes/"+r1, tm, routeBody("R1", "inactive")); r.Code != http.StatusOK {
		t.Fatalf("deactivate the route = %d %s", r.Code, r.Body)
	}
	got := decode[struct {
		RouteID, RouteName *string
		Status             string
	}](t, s.call("GET", "/transport-fees/"+f1, acct, ""))
	if got.RouteID == nil || *got.RouteID != r1 || got.RouteName == nil || *got.RouteName != "Loop R1" || got.Status != "active" {
		t.Errorf("a rate on a route made inactive = %+v, want it kept and active", got)
	}
	if n := s.listTotal(t, "/transport-fees?unlinked=false&status=active", acct); n != 2 {
		t.Errorf("active linked rates = %d, want 2", n)
	}
	// still active, it may be edited (a new amount) on its own inactive route; saved as inactive it keeps the route;
	// switched back to active it is refused
	edited := strings.Replace(rate("F1", "route", r1, "active"), `"amount":120000`, `"amount":130000`, 1)
	ok("edit an active rate on a route made inactive", s.call("PUT", "/transport-fees/"+f1, acct, edited), http.StatusOK)
	ok("save as inactive on its own inactive route", s.call("PUT", "/transport-fees/"+f1, acct, rate("F1", "route", r1, "inactive")), http.StatusOK)
	refused("reactivate on an inactive route", "PUT", "/transport-fees/"+f1, rate("F1", "route", r1, "active"), "routeId")
	// the route is active again: so may the rate be
	if r := s.call("PUT", "/transport-routes/"+r1, tm, routeBody("R1", "active")); r.Code != http.StatusOK {
		t.Fatalf("reactivate the route = %d %s", r.Code, r.Body)
	}
	ok("reactivate on an active route", s.call("PUT", "/transport-fees/"+f1, acct, rate("F1", "route", r1, "active")), http.StatusOK)
}
