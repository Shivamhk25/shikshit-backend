package apiv1_test

import (
	"net/http"
	"testing"
)

// TestTransportRoutesFollowThePermissionMatrix: the Transport manager manages routes (TRN-14); see transportMatrix for
// everyone else. The trips a route makes, its length and its time are checked; filters work; another institute's
// routes are invisible; every change is audited.
func TestTransportRoutesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	body := `{"code":"R1","name":"Route 1","runs":"both","origin":"Andheri","destination":"School","distanceMeters":12500,"estimatedMinutes":45}`
	rec := s.call("POST", "/transport-routes", tm, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("transport manager create = %d %s", rec.Code, rec.Body)
	}
	one := "/transport-routes/" + decode[idBody](t, rec).ID
	s.transportMatrix(t, "/transport-routes", one, body, "transport_routes")

	for name, b := range map[string]string{
		"code taken (any case)": `{"code":"r1","name":"x","runs":"drop","origin":"a","destination":"b","distanceMeters":10,"estimatedMinutes":5}`,
		"unknown runs":          `{"code":"R2","name":"x","runs":"weekly","origin":"a","destination":"b","distanceMeters":10,"estimatedMinutes":5}`,
		"zero distance":         `{"code":"R3","name":"x","runs":"drop","origin":"a","destination":"b","distanceMeters":0,"estimatedMinutes":5}`,
		"blank origin":          `{"code":"R4","name":"x","runs":"drop","origin":" ","destination":"b","distanceMeters":10,"estimatedMinutes":5}`,
		"over ten hours":        `{"code":"R5","name":"x","runs":"drop","origin":"a","destination":"b","distanceMeters":10,"estimatedMinutes":601}`,
	} {
		if r := s.call("POST", "/transport-routes", tm, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	rival := s.rivalInstitute(t)
	var rivalRoute string
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_routes (tenant_id, code, name, runs, origin, destination, distance_meters, estimated_minutes)
		VALUES ($1, 'R9', 'Rival route', 'pickup', 'a', 'b', 1000, 10) RETURNING id::text`, rival).Scan(&rivalRoute); err != nil {
		t.Fatal(err)
	}
	if r := s.call("GET", "/transport-routes/"+rivalRoute, tm, ""); r.Code != http.StatusNotFound {
		t.Errorf("other institute's route = %d, want 404", r.Code)
	}
	if r := s.call("PUT", one, tm, `{"code":"R1","name":"Route 1","runs":"pickup","origin":"Andheri","destination":"School","distanceMeters":13000,"estimatedMinutes":50,"status":"inactive"}`); r.Code != http.StatusOK {
		t.Errorf("edit = %d %s", r.Code, r.Body)
	}
	if n := s.listTotal(t, "/transport-routes?runs=pickup&status=inactive", tm); n != 1 {
		t.Errorf("inactive pickup routes = %d, want 1 (own institute only)", n)
	}
	if n := s.listTotal(t, "/transport-routes?runs=drop", tm); n != 0 {
		t.Errorf("drop routes = %d, want 0", n)
	}
	if r := s.call("DELETE", one, tm, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("GET", one, tm, ""); r.Code != http.StatusNotFound {
		t.Errorf("GET deleted = %d", r.Code)
	}
	if n := s.auditRows(t, "transport_route"); n < 3 {
		t.Errorf("audit rows = %d, want at least 3", n)
	}
}
