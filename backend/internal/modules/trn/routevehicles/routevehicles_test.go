package routevehicles_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/routevehicles"
)

func sp(s string) *string { return &s }

func assignment() routevehicles.Input {
	return routevehicles.Input{RouteID: "6f1c0a52-8d0e-4c1b-9a51-2f6a7e5d4c3b", VehicleID: "0b8e9d4a-1c2f-4e3d-8a7b-6c5d4e3f2a1b", EffectiveFrom: "2026-04-01",
		EffectiveTo: sp("2027-03-31"), MorningTripStart: sp("07:00"), EveningTripStart: sp(" ")}
}

func TestRouteVehicleRules(t *testing.T) {
	got, err := routevehicles.Normalise(assignment())
	if err != nil || got.Status != "active" || got.EveningTripStart != nil {
		t.Fatalf("%+v %v", got, err)
	}
	open := assignment()
	open.EffectiveTo = nil
	if _, err := routevehicles.Normalise(open); err != nil {
		t.Errorf("open-ended assignment refused: %v", err)
	}
	for name, change := range map[string]func(*routevehicles.Input){
		"no route":          func(r *routevehicles.Input) { r.RouteID = "" },
		"no vehicle":        func(r *routevehicles.Input) { r.VehicleID = "bus" },
		"no start":          func(r *routevehicles.Input) { r.EffectiveFrom = "" },
		"bad open start":    func(r *routevehicles.Input) { r.EffectiveFrom, r.EffectiveTo = "2026-02-30", nil },
		"ends before start": func(r *routevehicles.Input) { r.EffectiveTo = sp("2026-03-31") },
		"bad morning time":  func(r *routevehicles.Input) { r.MorningTripStart = sp("7am") },
		"bad evening time":  func(r *routevehicles.Input) { r.EveningTripStart = sp("14:60") },
		"bad status":        func(r *routevehicles.Input) { r.Status = "paused" },
	} {
		in := assignment()
		change(&in)
		if _, err := routevehicles.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
