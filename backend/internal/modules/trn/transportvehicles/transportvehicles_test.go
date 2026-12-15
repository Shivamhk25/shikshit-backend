package transportvehicles_test

import (
	"errors"
	"os"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/transportvehicles"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Run(m)) }

func bus(code, plate string) transportvehicles.Input {
	return transportvehicles.Input{Code: code, RegistrationNumber: plate, VehicleType: "bus", SeatingCapacity: 40, IsOwned: true}
}

// Plates are checked for shape only, so old, new, BH-series and temporary numbers fit; anything else is refused.
func TestRegistrationNumbersAreCheckedLoosely(t *testing.T) {
	for _, ok := range []string{"MH 12 AB 1234", "mh12ab1234", "22 BH 1234 AA", "DL-1C-1234", "KA 01 F 9"} {
		if _, err := transportvehicles.Normalise(bus("B", ok)); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "A1", "MH12#AB1234", "ABCDEFGH", "12345678", "-MH12AB1234", "MH12AB1234-", "MH 12 AB 1234 5678 90"} {
		var fe crud.FieldErrors
		if _, err := transportvehicles.Normalise(bus("B", bad)); !errors.As(err, &fe) || fe[0].Field != "registrationNumber" {
			t.Errorf("%q accepted or wrong field: %v", bad, err)
		}
	}
	got, _ := transportvehicles.Normalise(bus("B", "  mh 12\tab   1234 "))
	if got.RegistrationNumber != "MH 12 AB 1234" {
		t.Errorf("normalised plate = %q", got.RegistrationNumber)
	}
	for name, in := range map[string]transportvehicles.Input{
		"no seats":     {Code: "B", RegistrationNumber: "MH12AB1", VehicleType: "bus"},
		"too many":     {Code: "B", RegistrationNumber: "MH12AB1", VehicleType: "bus", SeatingCapacity: 101},
		"unknown type": {Code: "B", RegistrationNumber: "MH12AB1", VehicleType: "tram", SeatingCapacity: 10},
		"unknown fuel": {Code: "B", RegistrationNumber: "MH12AB1", VehicleType: "bus", SeatingCapacity: 10, FuelType: "coal"},
		"bad status":   {Code: "B", RegistrationNumber: "MH12AB1", VehicleType: "bus", SeatingCapacity: 10, Status: "sold"},
		"no code":      {RegistrationNumber: "MH12AB1", VehicleType: "bus", SeatingCapacity: 10},
	} {
		if _, err := transportvehicles.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// A plate is unique in an institute ignoring spaces and hyphens, but two institutes may record the same vehicle
// (a hired bus), and neither sees the other's.
func TestPlatesAreUniquePerInstituteAndRowsStayInTheirInstitute(t *testing.T) {
	f := modtest.New(t)
	svc := transportvehicles.Service{DB: f.App}
	alpha, bravo := modtest.In(f.Alpha), modtest.In(f.Bravo)
	a, err := svc.Create(alpha, f.Actor, bus("BUS-01", "MH 12 AB 1234"))
	if err != nil {
		t.Fatal(err)
	}
	if a.FuelType != nil || !a.IsOwned {
		t.Errorf("created = %+v", a)
	}
	var fe crud.FieldErrors
	if _, err := svc.Create(alpha, f.Actor, bus("BUS-02", "MH-12-AB-1234")); !errors.As(err, &fe) || fe[0].Code != "duplicate" || fe[0].Field != "registrationNumber" {
		t.Errorf("same plate, other spacing: %v", err)
	}
	if _, err := svc.Create(bravo, f.Actor, bus("BUS-01", "MH12AB1234")); err != nil {
		t.Errorf("same plate in another institute: %v", err)
	}
	if _, err := svc.Get(bravo, a.ID); !errors.Is(err, transportvehicles.ErrNotFound) {
		t.Errorf("another institute's vehicle: %v", err)
	}
	if err := svc.Delete(bravo, f.Actor, a.ID); !errors.Is(err, transportvehicles.ErrNotFound) {
		t.Errorf("delete across institutes: %v", err)
	}
	if n := f.AuditCount(t, "transport_vehicles.create"); n != 2 {
		t.Errorf("audit create rows = %d, want 2", n)
	}
}
