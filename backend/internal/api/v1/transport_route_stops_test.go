package apiv1_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// routeStopFieldCode returns the code of the first field error of a 400 answer.
func routeStopFieldCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	b := decode[struct {
		Errors []struct{ Field, Code string }
	}](t, rec)
	if len(b.Errors) == 0 {
		return ""
	}
	return b.Errors[0].Field + ":" + b.Errors[0].Code
}

// transportRow inserts a route or a stop of the demo institute straight into the database and returns its id.
func (s accessStack) transportRow(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var id string
	if err := s.adm.QueryRow(bg, sql, append([]any{s.tenantID}, args...)...).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

const (
	insertRoute = `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes)
		VALUES ($1, $2::text, $2::text, 'both', 'a', 'School', 9000, 40) RETURNING id::text`
	insertStop = `INSERT INTO transport_stops (tenant_id, code, name) VALUES ($1, $2::text, $2::text) RETURNING id::text`
)

// routeOrder lists a route's stops as "name@number" in stop order.
func (s accessStack) routeOrder(t *testing.T, tok, route string) string {
	t.Helper()
	r := s.call("GET", "/transport-route-stop-mappings?routeId="+route+"&sort=stopNumber", tok, "")
	if r.Code != http.StatusOK {
		t.Fatalf("list = %d %s", r.Code, r.Body)
	}
	var out []string
	for _, it := range decode[struct {
		Items []struct {
			StopName   string
			StopNumber int
		}
	}](t, r).Items {
		out = append(out, fmt.Sprintf("%s@%d", it.StopName, it.StopNumber))
	}
	return strings.Join(out, ",")
}

// TestRouteStopsKeepTheirOrder: the Transport manager builds a route's stops (TRN-19). 0 adds at the end, a number in
// the middle moves the later stops down, a move or a removal renumbers the rest without gaps, times may not go back
// along a run, a stop is on a route once, and a route or stop in use cannot be deleted.
func TestRouteStopsKeepTheirOrder(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	route, other := s.transportRow(t, insertRoute, "R1"), s.transportRow(t, insertRoute, "R2")
	a, b, c, d := s.transportRow(t, insertStop, "A"), s.transportRow(t, insertStop, "B"), s.transportRow(t, insertStop, "C"), s.transportRow(t, insertStop, "D")
	body := func(stop string, n int, extra string) string {
		return fmt.Sprintf(`{"routeId":"%s","stopId":"%s","stopNumber":%d,"stopType":"both"%s}`, route, stop, n, extra)
	}
	add := func(stop string, n int, extra string) string {
		t.Helper()
		r := s.call("POST", "/transport-route-stop-mappings", tm, body(stop, n, extra))
		if r.Code != http.StatusCreated {
			t.Fatalf("add %d = %d %s", n, r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	ma := add(a, 0, `,"pickupArrival":"07:00","pickupDeparture":"07:02"`)
	mb := add(b, 0, `,"pickupArrival":"07:20"`)
	mc := add(c, 1, "")
	if got := s.routeOrder(t, tm, route); got != "C@1,A@2,B@3" {
		t.Fatalf("after inserting at 1: %s", got)
	}
	one := "/transport-route-stop-mappings/" + mc
	s.transportMatrix(t, "/transport-route-stop-mappings", one, body(d, 0, ""), "transport_route_stop_mappings")

	for name, tc := range map[string]struct{ body, want string }{
		"past the end":           {body(d, 5, ""), "stopNumber:out_of_range"},
		"stop already on route":  {body(a, 0, ""), "stopId:duplicate"},
		"pickup time goes back":  {body(d, 3, `,"pickupArrival":"07:01"`), "pickupArrival:out_of_order"},
		"leaves before arriving": {body(d, 0, `,"dropArrival":"15:10","dropDeparture":"15:00"`), "dropDeparture:before_arrival"},
		"unknown route":          {strings.Replace(body(d, 0, ""), route, a, 1), "routeId:not_found"},
		"unknown stop":           {body(route, 0, ""), "stopId:not_found"},
	} {
		r := s.call("POST", "/transport-route-stop-mappings", tm, tc.body)
		if r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != tc.want {
			t.Errorf("%s = %d %s, want %s", name, r.Code, r.Body, tc.want)
		}
	}
	if got := s.routeOrder(t, tm, route); got != "C@1,A@2,B@3" {
		t.Fatalf("a refused add changed the order: %s", got)
	}
	add(d, 3, `,"pickupArrival":"07:10"`)
	if got := s.routeOrder(t, tm, route); got != "C@1,A@2,D@3,B@4" {
		t.Errorf("after inserting at 3: %s", got)
	}

	put := func(id, stop string, n int, extra string) *httptest.ResponseRecorder {
		return s.call("PUT", "/transport-route-stop-mappings/"+id, tm, body(stop, n, extra))
	}
	for _, step := range []struct {
		id, stop string
		n        int
		want     string
	}{{mc, c, 4, "A@1,D@2,B@3,C@4"}, {mc, c, 1, "C@1,A@2,D@3,B@4"}, {mc, c, 0, "A@1,D@2,B@3,C@4"}, {mb, b, 3, "A@1,D@2,B@3,C@4"}} {
		if r := put(step.id, step.stop, step.n, ""); r.Code != http.StatusOK {
			t.Fatalf("move to %d = %d %s", step.n, r.Code, r.Body)
		}
		if got := s.routeOrder(t, tm, route); got != step.want {
			t.Errorf("after moving to %d: %s, want %s", step.n, got, step.want)
		}
	}
	if r := put(mc, c, 5, ""); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "stopNumber:out_of_range" {
		t.Errorf("move past the end = %d %s", r.Code, r.Body)
	}
	if r := put(ma, a, 4, `,"pickupArrival":"07:00"`); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "pickupArrival:out_of_order" {
		t.Errorf("move A behind later pickups = %d %s", r.Code, r.Body)
	}
	if r := put(ma, a, 4, `,"pickupArrival":"07:00","status":"inactive"`); r.Code != http.StatusOK {
		t.Errorf("an inactive stop's times are not part of the run = %d %s", r.Code, r.Body)
	}
	moved := strings.Replace(body(c, 0, ""), route, other, 1)
	if r := s.call("PUT", one, tm, moved); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "routeId:fixed" {
		t.Errorf("move to another route = %d %s", r.Code, r.Body)
	}

	rival := s.rivalInstitute(t)
	var rivalRoute, rivalStop, rivalMapping string
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes)
		VALUES ($1, 'R9', 'Rival', 'both', 'a', 'b', 10, 5) RETURNING id::text`, rival).Scan(&rivalRoute); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_stops (tenant_id, code, name) VALUES ($1, 'S9', 'Rival') RETURNING id::text`, rival).Scan(&rivalStop); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_route_stops (tenant_id, route_id, stop_id, stop_number, stop_type) VALUES ($1, $2, $3, 1, 'both') RETURNING id::text`,
		rival, rivalRoute, rivalStop).Scan(&rivalMapping); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][2]string{{"GET", ""}, {"PUT", body(a, 0, "")}, {"DELETE", ""}} {
		if r := s.call(o[0], "/transport-route-stop-mappings/"+rivalMapping, tm, o[1]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	if r := s.call("POST", "/transport-route-stop-mappings", tm, fmt.Sprintf(`{"routeId":"%s","stopId":"%s","stopNumber":0,"stopType":"both"}`, rivalRoute, a)); r.Code != http.StatusBadRequest {
		t.Errorf("another institute's route = %d", r.Code)
	}
	if n := s.listTotal(t, "/transport-route-stop-mappings", tm); n != 4 {
		t.Errorf("route stops listed = %d, want 4 (own institute only)", n)
	}

	for _, p := range []string{"/transport-routes/" + route, "/transport-stops/" + d} {
		if r := s.call("DELETE", p, tm, ""); r.Code != http.StatusConflict || decode[problemBody](t, r).Code != "in_use" {
			t.Errorf("DELETE %s in use = %d %s", p, r.Code, r.Body)
		}
	}
	if r := s.call("DELETE", one, tm, ""); r.Code != http.StatusNoContent {
		t.Fatalf("remove C = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/transport-route-stop-mappings/"+mb, tm, ""); r.Code != http.StatusNoContent {
		t.Fatalf("remove B = %d %s", r.Code, r.Body)
	}
	if got := s.routeOrder(t, tm, route); got != "D@1,A@2" {
		t.Errorf("after removing B and C: %s", got)
	}
	if r := s.call("DELETE", "/transport-stops/"+c, tm, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete a stop no route uses = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", "/transport-route-stop-mappings", tm, body(c, 0, "")); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "stopId:not_found" {
		t.Errorf("add a deleted stop = %d %s", r.Code, r.Body)
	}
	if n := s.auditRows(t, "transport_route_stop"); n < 10 {
		t.Errorf("audit rows = %d, want at least 10", n)
	}
}

// TestDropRunMayGoEitherWay: the evening drop may visit the stops in reverse (founder answer A-36). Drop times may get
// earlier as the stop number rises, but not change direction part way; phones can ask for the active stops only.
func TestDropRunMayGoEitherWay(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	route := s.transportRow(t, insertRoute, "R1")
	a, b, c := s.transportRow(t, insertStop, "A"), s.transportRow(t, insertStop, "B"), s.transportRow(t, insertStop, "C")
	add := func(stop, extra string) *httptest.ResponseRecorder {
		return s.call("POST", "/transport-route-stop-mappings", tm, fmt.Sprintf(`{"routeId":"%s","stopId":"%s","stopNumber":0,"stopType":"both"%s}`, route, stop, extra))
	}
	if r := add(a, `,"pickupArrival":"07:00","dropArrival":"15:30"`); r.Code != http.StatusCreated {
		t.Fatalf("add A = %d %s", r.Code, r.Body)
	}
	mb := add(b, `,"pickupArrival":"07:10","dropArrival":"15:20","dropDeparture":"15:21"`)
	if mb.Code != http.StatusCreated {
		t.Fatalf("reverse drop refused = %d %s", mb.Code, mb.Body)
	}
	r := add(c, `,"dropArrival":"15:25"`)
	if r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "dropArrival:out_of_order" || !strings.Contains(r.Body.String(), "stop 3 (C)") {
		t.Errorf("drop changing direction = %d %s", r.Code, r.Body)
	}
	if r := add(c, `,"dropArrival":"15:10"`); r.Code != http.StatusCreated {
		t.Errorf("reverse drop at stop 3 = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", "/transport-route-stop-mappings/"+decode[idBody](t, mb).ID, tm,
		fmt.Sprintf(`{"routeId":"%s","stopId":"%s","stopNumber":2,"stopType":"both","status":"inactive"}`, route, b)); r.Code != http.StatusOK {
		t.Fatalf("make B inactive = %d %s", r.Code, r.Body)
	}
	if n := s.listTotal(t, "/transport-route-stop-mappings?routeId="+route+"&status=active", tm); n != 2 {
		t.Errorf("active stops listed = %d, want 2", n)
	}
}
