package apiv1_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestTransportRouteShift (A-32 b): a route may name its shift (up to 30 characters, blank = none); the list filters
// on it ignoring case.
func TestTransportRouteShift(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	route := func(code, shift string) string {
		return fmt.Sprintf(`{"code":%q,"name":"Route","runs":"both","origin":"a","destination":"b","distanceMeters":1000,"estimatedMinutes":20,"shift":%s}`, code, shift)
	}
	r := s.call("POST", "/transport-routes", tm, route("R1", `" Morning shift "`))
	if got := decode[struct{ Shift *string }](t, r); r.Code != http.StatusCreated || got.Shift == nil || *got.Shift != "Morning shift" {
		t.Fatalf("create with a shift = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/transport-routes", tm, route("R2", `"  "`))
	if got := decode[struct{ Shift *string }](t, r); r.Code != http.StatusCreated || got.Shift != nil {
		t.Errorf("a blank shift = %d %s, want none", r.Code, r.Body)
	}
	if r := s.call("POST", "/transport-routes", tm, route("R3", `"Evening shift for the senior wing"`)); r.Code != http.StatusBadRequest {
		t.Errorf("a 33-character shift = %d, want 400", r.Code)
	}
	if n := s.listTotal(t, "/transport-routes?shift=morning%20SHIFT", tm); n != 1 {
		t.Errorf("routes in the morning shift (any case) = %d, want 1", n)
	}
	if n := s.listTotal(t, "/transport-routes?shift=Evening", tm); n != 0 {
		t.Errorf("routes in the evening shift = %d, want 0", n)
	}
}

// TestTransportVehicleDocuments (A-32 c): the four expiry dates round-trip; the read model says expired or expiring
// soon by the earliest one (India time) and the documentStatus filter lists by it.
func TestTransportVehicleDocuments(t *testing.T) {
	s := newAccessStack(t)
	tm := s.transportUser(t, "tman", "transport_manager")
	loc, _ := time.LoadLocation("Asia/Kolkata")
	day := func(n int) string { return time.Now().In(loc).AddDate(0, 0, n).Format("2006-01-02") }
	vehicle := func(code, plate, docs string) string {
		return fmt.Sprintf(`{"code":%q,"registrationNumber":%q,"vehicleType":"bus","seatingCapacity":30%s}`, code, plate, docs)
	}
	type docs struct {
		FitnessExpiresOn, PermitExpiresOn, InsuranceExpiresOn, PucExpiresOn, DocumentStatus *string
	}
	r := s.call("POST", "/transport-vehicles", tm, vehicle("B1", "MH 01 AA 1", fmt.Sprintf(`,"fitnessExpiresOn":%q,"permitExpiresOn":%q,"insuranceExpiresOn":%q,"pucExpiresOn":%q`, day(400), day(90), day(12), day(-3))))
	got := decode[docs](t, r)
	if r.Code != http.StatusCreated || got.FitnessExpiresOn == nil || *got.FitnessExpiresOn != day(400) || got.PucExpiresOn == nil || got.DocumentStatus == nil || *got.DocumentStatus != "expired" {
		t.Fatalf("create = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/transport-vehicles", tm, vehicle("B2", "MH 01 AA 2", fmt.Sprintf(`,"insuranceExpiresOn":%q`, day(12))))
	if got := decode[docs](t, r); r.Code != http.StatusCreated || got.DocumentStatus == nil || *got.DocumentStatus != "expiring_soon" {
		t.Errorf("insurance in 12 days = %d %s", r.Code, r.Body)
	}
	r = s.call("POST", "/transport-vehicles", tm, vehicle("B3", "MH 01 AA 3", ""))
	if got := decode[docs](t, r); r.Code != http.StatusCreated || got.DocumentStatus != nil {
		t.Errorf("no dates = %d %s, want a null status", r.Code, r.Body)
	}
	for status, want := range map[string]int{"expired": 1, "expiring_soon": 1, "valid": 0} {
		if n := s.listTotal(t, "/transport-vehicles?documentStatus="+status, tm); n != want {
			t.Errorf("documentStatus=%s = %d, want %d", status, n, want)
		}
	}
	if r := s.call("GET", "/transport-vehicles?documentStatus=lapsed", tm, ""); r.Code != http.StatusBadRequest {
		t.Errorf("an unknown documentStatus = %d, want 400", r.Code)
	}
	if r := s.call("POST", "/transport-vehicles", tm, vehicle("B4", "MH 01 AA 4", `,"permitExpiresOn":"31-12-2026"`)); r.Code != http.StatusBadRequest {
		t.Errorf("a date in the wrong form = %d, want 400", r.Code)
	}
}
