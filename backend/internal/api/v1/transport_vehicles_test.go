package apiv1_test

import (
	"net/http"
	"testing"
)

// TestTransportVehiclesFollowThePermissionMatrix: the Transport manager manages vehicles (TRN-15); see transportMatrix
// for everyone else. Plates are checked for shape, stored in capitals and unique ignoring spaces and hyphens within an
// institute (not across institutes); filters and plate search work; every change is audited.
func TestTransportVehiclesFollowThePermissionMatrix(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	body := `{"code":"BUS-01","registrationNumber":" mh 12  ab 1234 ","vehicleType":"bus","seatingCapacity":40,"fuelType":"diesel"}`
	rec := s.call("POST", "/transport-vehicles", tm, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("transport manager create = %d %s", rec.Code, rec.Body)
	}
	v := decode[struct {
		ID, RegistrationNumber, Status string
		IsOwned                        bool
	}](t, rec)
	if v.RegistrationNumber != "MH 12 AB 1234" || v.Status != "active" || !v.IsOwned {
		t.Errorf("created = %+v", v)
	}
	one := "/transport-vehicles/" + v.ID
	s.transportMatrix(t, "/transport-vehicles", one, body, "transport_vehicles")

	for name, b := range map[string]string{
		"plate taken (no spaces)": `{"code":"BUS-03","registrationNumber":"MH12AB1234","vehicleType":"bus","seatingCapacity":40}`,
		"plate taken (hyphens)":   `{"code":"BUS-03","registrationNumber":"MH-12-AB-1234","vehicleType":"bus","seatingCapacity":40}`,
		"plate with symbols":      `{"code":"BUS-04","registrationNumber":"MH12#AB1234","vehicleType":"bus","seatingCapacity":40}`,
		"plate too short":         `{"code":"BUS-05","registrationNumber":"A1","vehicleType":"bus","seatingCapacity":40}`,
		"no seats":                `{"code":"BUS-06","registrationNumber":"DL 1C 1234","vehicleType":"bus","seatingCapacity":0}`,
		"unknown fuel":            `{"code":"BUS-07","registrationNumber":"DL 1C 1235","vehicleType":"bus","seatingCapacity":10,"fuelType":"coal"}`,
		"code taken (any case)":   `{"code":"bus-01","registrationNumber":"DL 1C 1236","vehicleType":"van","seatingCapacity":10}`,
	} {
		if r := s.call("POST", "/transport-vehicles", tm, b); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	// another institute's vehicle is invisible, and its plate is no clash here
	rival := s.rivalInstitute(t)
	var rivalVehicle string
	if err := s.adm.QueryRow(bg, `INSERT INTO transport_vehicles (tenant_id, code, registration_number, vehicle_type, seating_capacity) VALUES ($1, 'BUS-02', '22 BH 1234 AA', 'bus', 30) RETURNING id::text`, rival).Scan(&rivalVehicle); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][3]string{{"GET", "/transport-vehicles/" + rivalVehicle, ""}, {"PUT", "/transport-vehicles/" + rivalVehicle, body}, {"DELETE", "/transport-vehicles/" + rivalVehicle, ""}} {
		if r := s.call(o[0], o[1], tm, o[2]); r.Code != http.StatusNotFound {
			t.Errorf("other institute %s = %d, want 404", o[0], r.Code)
		}
	}
	if r := s.call("POST", "/transport-vehicles", tm, `{"code":"VAN-01","registrationNumber":"22 BH 1234 AA","vehicleType":"van","seatingCapacity":12,"isOwned":false,"status":"under_maintenance"}`); r.Code != http.StatusCreated {
		t.Errorf("hired BH-series van = %d %s", r.Code, r.Body)
	}
	if n := s.listTotal(t, "/transport-vehicles?isOwned=false&vehicleType=van&status=under_maintenance", tm); n != 1 {
		t.Errorf("hired vans in maintenance = %d, want 1", n)
	}
	if owned, hired := s.listTotal(t, "/transport-vehicles?isOwned=true", tm), s.listTotal(t, "/transport-vehicles?isOwned=false", tm); owned != 1 || hired != 1 {
		t.Errorf("owned %d, hired %d, want 1 and 1", owned, hired)
	}
	if n := s.listTotal(t, "/transport-vehicles?q=MH12AB", tm); n != 1 {
		t.Errorf("search a plate without spaces = %d, want 1", n)
	}
	if r := s.call("GET", "/transport-vehicles?fuelType=coal", tm, ""); r.Code != http.StatusBadRequest {
		t.Errorf("unknown fuel filter = %d", r.Code)
	}
	if r := s.call("DELETE", one, tm, ""); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := s.call("POST", "/transport-vehicles", tm, body); r.Code != http.StatusCreated {
		t.Errorf("reuse a deleted vehicle's code and plate = %d %s", r.Code, r.Body)
	}
	if n := s.auditRows(t, "transport_vehicle"); n < 4 {
		t.Errorf("audit rows = %d, want at least 4", n)
	}
}

// TestTransportMastersAreHiddenWhenTheModuleIsOff: an institute without the transport module (the Standard plan) gets
// 404 on every transport master, even as Admin.
func TestTransportMastersAreHiddenWhenTheModuleIsOff(t *testing.T) {
	s := newAccessStack(t)
	boss := s.signIn(t, "boss").AccessToken
	if _, err := s.adm.Exec(bg, `UPDATE tenant_modules SET enabled = false WHERE tenant_id = $1 AND module_code = 'trn'`, s.tenantID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/transport-stops", "/transport-routes", "/transport-vehicles", "/transport-route-stop-mappings", "/transport-route-vehicle-mappings"} {
		if r := s.call("GET", p, boss, ""); r.Code != http.StatusNotFound {
			t.Errorf("GET %s with the module off = %d, want 404", p, r.Code)
		}
		if r := s.call("POST", p, boss, `{}`); r.Code != http.StatusNotFound {
			t.Errorf("POST %s with the module off = %d, want 404", p, r.Code)
		}
	}
}
