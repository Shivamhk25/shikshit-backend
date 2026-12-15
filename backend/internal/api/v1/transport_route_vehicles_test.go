package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
)

const insertVehicle = `INSERT INTO transport_vehicles (tenant_id, code, registration_number, vehicle_type, seating_capacity)
	VALUES ($1, $2::text, $3::text, 'bus', 40) RETURNING id::text`

// TestRouteVehiclesServeOneRouteAtATime: the Transport manager assigns vehicles to routes (TRN-16). A vehicle cannot
// have two active assignments that share a day (both ends count); an inactive one does not block; a route may have
// several vehicles, which each assignment reports, as it reports a vehicle out of service; a route or vehicle in use
// cannot be deleted.
func TestRouteVehiclesServeOneRouteAtATime(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	r1, r2 := s.transportRow(t, insertRoute, "R1"), s.transportRow(t, insertRoute, "R2")
	v1, v2 := s.transportRow(t, insertVehicle, "BUS-1", "MH 12 AB 1234"), s.transportRow(t, insertVehicle, "BUS-2", "MH 12 AB 5678")
	body := func(route, vehicle, from, to, extra string) string {
		end := "null"
		if to != "" {
			end = `"` + to + `"`
		}
		return fmt.Sprintf(`{"routeId":"%s","vehicleId":"%s","effectiveFrom":"%s","effectiveTo":%s%s}`, route, vehicle, from, end, extra)
	}
	path := "/transport-route-vehicle-mappings"
	add := func(b string) string {
		t.Helper()
		r := s.call("POST", path, tm, b)
		if r.Code != http.StatusCreated {
			t.Fatalf("assign = %d %s", r.Code, r.Body)
		}
		return decode[idBody](t, r).ID
	}
	type row struct {
		ID, VehicleCode, VehicleStatus, MorningTripStart string
		Seats, OtherVehiclesOnRoute                      int
	}
	get := func(id string) row {
		t.Helper()
		r := s.call("GET", path+"/"+id, tm, "")
		if r.Code != http.StatusOK {
			t.Fatalf("GET = %d %s", r.Code, r.Body)
		}
		return decode[row](t, r)
	}

	year := add(body(r1, v1, "2026-04-01", "2027-03-31", `,"morningTripStart":"07:00","eveningTripStart":"14:30"`))
	if g := get(year); g.VehicleCode != "BUS-1" || g.Seats != 40 || g.VehicleStatus != "active" || g.MorningTripStart != "07:00" || g.OtherVehiclesOnRoute != 0 {
		t.Errorf("created = %+v", g)
	}
	one := path + "/" + year
	s.transportMatrix(t, path, one, body(r1, v1, "2026-04-01", "2027-03-31", ""), "transport_route_vehicle_mappings")

	for name, tc := range map[string]struct{ body, want string }{
		"same vehicle, other route, overlapping": {body(r2, v1, "2026-06-01", "", ""), "vehicleId:overlap"},
		"starts on the last day":                 {body(r2, v1, "2027-03-31", "2027-06-30", ""), "vehicleId:overlap"},
		"ends on the first day":                  {body(r2, v1, "2025-04-01", "2026-04-01", ""), "vehicleId:overlap"},
		"same route again":                       {body(r1, v1, "2026-05-01", "2026-05-31", ""), "vehicleId:overlap"},
		"ends before it starts":                  {body(r2, v2, "2026-04-01", "2026-03-31", ""), "effectiveTo:before_start"},
		"bad trip time":                          {body(r2, v2, "2026-04-01", "", `,"eveningTripStart":"2:30pm"`), "eveningTripStart:invalid_time"},
		"unknown vehicle":                        {body(r2, r1, "2026-04-01", "", ""), "vehicleId:not_found"},
		"unknown route":                          {body(v2, v2, "2026-04-01", "", ""), "routeId:not_found"},
	} {
		r := s.call("POST", path, tm, tc.body)
		if r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != tc.want {
			t.Errorf("%s = %d %s, want %s", name, r.Code, r.Body, tc.want)
		}
	}
	next := add(body(r2, v1, "2027-04-01", "", ""))
	spare := add(body(r1, v1, "2026-06-01", "2026-06-30", `,"status":"inactive"`))
	if r := s.call("PUT", path+"/"+spare, tm, body(r1, v1, "2026-06-01", "2026-06-30", "")); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "vehicleId:overlap" {
		t.Errorf("activate an overlapping assignment = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", one, tm, body(r1, v1, "2026-04-01", "2027-03-30", "")); r.Code != http.StatusOK {
		t.Errorf("an assignment does not clash with itself = %d %s", r.Code, r.Body)
	}

	shared := add(body(r1, v2, "2027-01-01", "", ""))
	if _, err := s.adm.Exec(bg, `UPDATE transport_vehicles SET status = 'under_maintenance' WHERE id = $1`, v2); err != nil {
		t.Fatal(err)
	}
	if g := get(shared); g.OtherVehiclesOnRoute != 1 || g.VehicleStatus != "under_maintenance" {
		t.Errorf("second vehicle on R1 = %+v", g)
	}
	if g := get(year); g.OtherVehiclesOnRoute != 1 {
		t.Errorf("first vehicle on R1 = %+v", g)
	}
	if g := get(next); g.OtherVehiclesOnRoute != 0 {
		t.Errorf("R2 from 2027-04-01 = %+v", g)
	}
	if g := get(spare); g.OtherVehiclesOnRoute != 0 {
		t.Errorf("an inactive assignment reports no conflict: %+v", g)
	}
	for q, want := range map[string]int{"?vehicleId=" + v1: 3, "?routeId=" + r1: 3, "?routeId=" + r2 + "&status=active": 1, "?q=BUS-2": 1} {
		if n := s.listTotal(t, path+q, tm); n != want {
			t.Errorf("list %s = %d, want %d", q, n, want)
		}
	}

	rival := s.rivalInstitute(t)
	var rr, rv, rm string
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes)
		VALUES ($1, 'R9', 'Rival', 'both', 'a', 'b', 10, 5) RETURNING id::text`, rival).Scan(&rr); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_vehicles (tenant_id, code, registration_number, vehicle_type, seating_capacity)
		VALUES ($1, 'BUS-9', 'KA 01 AA 0001', 'bus', 30) RETURNING id::text`, rival).Scan(&rv); err != nil {
		t.Fatal(err)
	}
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_route_vehicles (tenant_id, route_id, vehicle_id, effective_from) VALUES ($1, $2, $3, '2026-04-01') RETURNING id::text`,
		rival, rr, rv).Scan(&rm); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][2]string{{"GET", ""}, {"PUT", body(r1, v1, "2030-01-01", "", "")}, {"DELETE", ""}} {
		if r := s.call(o[0], path+"/"+rm, tm, o[1]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	if r := s.call("POST", path, tm, body(r1, rv, "2030-01-01", "", "")); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "vehicleId:not_found" {
		t.Errorf("another institute's vehicle = %d %s", r.Code, r.Body)
	}

	for _, p := range []string{"/transport-vehicles/" + v2, "/transport-routes/" + r1} {
		if r := s.call("DELETE", p, tm, ""); r.Code != http.StatusConflict || decode[problemBody](t, r).Code != "in_use" {
			t.Errorf("DELETE %s in use = %d %s", p, r.Code, r.Body)
		}
	}
	if r := s.call("DELETE", path+"/"+shared, tm, ""); r.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s", r.Code, r.Body)
	}
	if r := s.call("DELETE", "/transport-vehicles/"+v2, tm, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete a vehicle no longer assigned = %d %s", r.Code, r.Body)
	}
	if r := s.call("POST", path, tm, body(r2, v2, "2030-01-01", "", "")); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "vehicleId:not_found" {
		t.Errorf("assign a deleted vehicle = %d %s", r.Code, r.Body)
	}
	if n := s.auditRows(t, "transport_route_vehicle"); n < 6 {
		t.Errorf("audit rows = %d, want at least 6", n)
	}
}

// TestInactiveVehicleIsNotAssigned: an active assignment needs a vehicle that is not out of use (founder answer A-36).
// An inactive vehicle is refused on create and on update to active; one under maintenance is allowed and shows as
// the vehicleStatus conflict; an inactive assignment may keep an inactive vehicle.
func TestInactiveVehicleIsNotAssigned(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	route := s.transportRow(t, insertRoute, "R1")
	off, shop := s.transportRow(t, insertVehicle, "BUS-1", "MH 12 AB 1234"), s.transportRow(t, insertVehicle, "BUS-2", "MH 12 AB 5678")
	if _, err := s.adm.Exec(bg, `UPDATE transport_vehicles SET status = CASE WHEN id = $1 THEN 'inactive' ELSE 'under_maintenance' END WHERE id IN ($1, $2)`, off, shop); err != nil {
		t.Fatal(err)
	}
	path := "/transport-route-vehicle-mappings"
	body := func(vehicle, from, extra string) string {
		return fmt.Sprintf(`{"routeId":"%s","vehicleId":"%s","effectiveFrom":"%s"%s}`, route, vehicle, from, extra)
	}
	if r := s.call("POST", path, tm, body(off, "2026-04-01", "")); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "vehicleId:vehicle_inactive" {
		t.Errorf("assign an inactive vehicle = %d %s", r.Code, r.Body)
	}
	r := s.call("POST", path, tm, body(off, "2026-04-01", `,"status":"inactive"`))
	if r.Code != http.StatusCreated {
		t.Fatalf("inactive assignment of an inactive vehicle = %d %s", r.Code, r.Body)
	}
	kept := path + "/" + decode[idBody](t, r).ID
	if r := s.call("PUT", kept, tm, body(off, "2026-04-01", `,"status":"active"`)); r.Code != http.StatusBadRequest || routeStopFieldCode(t, r) != "vehicleId:vehicle_inactive" {
		t.Errorf("update to active with an inactive vehicle = %d %s", r.Code, r.Body)
	}
	if r := s.call("PUT", kept, tm, body(off, "2026-04-01", `,"status":"inactive","remarks":"Kept for the record"`)); r.Code != http.StatusOK {
		t.Errorf("an inactive assignment keeps its inactive vehicle = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", path, tm, body(shop, "2026-04-01", ""))
	if r.Code != http.StatusCreated || decode[struct{ VehicleStatus string }](t, r).VehicleStatus != "under_maintenance" {
		t.Errorf("assign a vehicle under maintenance = %d %s", r.Code, r.Body)
	}
}
