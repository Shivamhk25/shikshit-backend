package transportroutes_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/transportroutes"
)

func route() transportroutes.Input {
	return transportroutes.Input{Code: "R1", Name: "Route 1", Runs: "both", Origin: "Andheri", Destination: "School", DistanceMeters: 12500, EstimatedMinutes: 45}
}

func TestRouteRules(t *testing.T) {
	if got, err := transportroutes.Normalise(route()); err != nil || got.Status != "active" {
		t.Fatalf("%+v %v", got, err)
	}
	for name, change := range map[string]func(*transportroutes.Input){
		"unknown runs":   func(r *transportroutes.Input) { r.Runs = "weekly" },
		"no runs":        func(r *transportroutes.Input) { r.Runs = "" },
		"blank origin":   func(r *transportroutes.Input) { r.Origin = "  " },
		"no destination": func(r *transportroutes.Input) { r.Destination = "" },
		"zero distance":  func(r *transportroutes.Input) { r.DistanceMeters = 0 },
		"too far":        func(r *transportroutes.Input) { r.DistanceMeters = 500001 },
		"zero minutes":   func(r *transportroutes.Input) { r.EstimatedMinutes = 0 },
		"too long":       func(r *transportroutes.Input) { r.EstimatedMinutes = 601 },
		"bad status":     func(r *transportroutes.Input) { r.Status = "paused" },
	} {
		in := route()
		change(&in)
		if _, err := transportroutes.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
