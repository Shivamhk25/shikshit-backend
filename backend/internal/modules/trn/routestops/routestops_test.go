package routestops_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/routestops"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

func sp(s string) *string { return &s }

func stop() routestops.Input {
	return routestops.Input{RouteID: "6f1c0a52-8d0e-4c1b-9a51-2f6a7e5d4c3b", StopID: "0b8e9d4a-1c2f-4e3d-8a7b-6c5d4e3f2a1b", StopType: "pickup",
		PickupArrival: sp("07:10"), PickupDeparture: sp("07:12")}
}

func TestRouteStopRules(t *testing.T) {
	if got, err := routestops.Normalise(stop()); err != nil || got.Status != "active" || got.StopNumber != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	blank := stop()
	blank.DropArrival = sp("  ")
	if got, err := routestops.Normalise(blank); err != nil || got.DropArrival != nil {
		t.Errorf("blank time should be stored as empty: %+v %v", got, err)
	}
	for name, change := range map[string]func(*routestops.Input){
		"no route":              func(r *routestops.Input) { r.RouteID = "" },
		"no stop":               func(r *routestops.Input) { r.StopID = "x" },
		"negative number":       func(r *routestops.Input) { r.StopNumber = -1 },
		"number too high":       func(r *routestops.Input) { r.StopNumber = 201 },
		"unknown type":          func(r *routestops.Input) { r.StopType = "school" },
		"bad time":              func(r *routestops.Input) { r.PickupArrival = sp("7:10") },
		"hour 24":               func(r *routestops.Input) { r.DropDeparture = sp("24:00") },
		"leaves before arrival": func(r *routestops.Input) { r.PickupDeparture = sp("07:09") },
		"drop leaves early":     func(r *routestops.Input) { r.DropArrival, r.DropDeparture = sp("15:00"), sp("14:59") },
		"negative distance":     func(r *routestops.Input) { d := -1; r.DistanceFromPreviousMeters = &d },
		"bad status":            func(r *routestops.Input) { r.Status = "paused" },
	} {
		in := stop()
		change(&in)
		if _, err := routestops.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestTimesFollowTheStopOrder(t *testing.T) {
	at := func(n int, pa, pd, da, dd string) routestops.Timing {
		opt := func(s string) *string {
			if s == "" {
				return nil
			}
			return &s
		}
		return routestops.Timing{Number: n, Name: "S", PickupArrival: opt(pa), PickupDeparture: opt(pd), DropArrival: opt(da), DropDeparture: opt(dd)}
	}
	ok := [][]routestops.Timing{
		{at(1, "07:00", "07:02", "15:00", "15:01"), at(2, "", "", "", ""), at(3, "07:10", "07:10", "15:20", "")},
		{at(1, "07:00", "", "", ""), at(2, "07:00", "", "", "")}, // two stops in the same minute
		{},
		// The evening drop may run in reverse: drop times get earlier as the stop number rises.
		{at(1, "07:00", "", "15:30", "15:31"), at(2, "07:05", "", "", ""), at(3, "07:10", "", "15:20", "15:22"), at(4, "", "", "15:10", "")},
		{at(1, "", "", "15:30", ""), at(2, "", "", "15:30", ""), at(3, "", "", "15:20", "")},           // same minute, then reverse
		{at(1, "", "", "15:00", "15:00"), at(2, "", "", "15:00", "15:05"), at(3, "", "", "15:05", "")}, // forward, touching
		{at(1, "07:00", "", "", ""), at(2, "", "", "", "15:40")},                                       // a single drop time
	}
	for i, stops := range ok {
		if err := routestops.TimesInOrder(stops); err != nil {
			t.Errorf("case %d refused: %v", i, err)
		}
	}
	bad := map[string][]routestops.Timing{
		"pickup goes back":                 {at(1, "07:10", "", "", ""), at(2, "07:05", "", "", "")},
		"pickup back after a gap":          {at(1, "07:00", "07:15", "", ""), at(2, "", "", "", ""), at(3, "07:14", "", "", "")},
		"departure before next stop's arr": {at(1, "", "07:20", "", ""), at(2, "", "07:19", "", "")},
		"drop forward, then back":          {at(1, "", "", "15:00", ""), at(2, "", "", "15:10", ""), at(3, "", "", "15:05", "")},
		"drop reverse, then forward":       {at(1, "", "", "15:30", ""), at(2, "", "", "15:20", ""), at(3, "", "", "15:40", "")},
		"drop forward after a gap":         {at(1, "", "", "15:30", ""), at(2, "", "", "15:30", ""), at(3, "", "", "15:20", ""), at(4, "", "", "", ""), at(5, "", "", "15:25", "")},
		"drop stops overlap":               {at(1, "", "", "15:00", "15:10"), at(2, "", "", "15:05", "15:20")},
	}
	for name, stops := range bad {
		err := routestops.TimesInOrder(stops)
		var fe crud.FieldErrors
		if !errors.As(err, &fe) || fe[0].Code != "out_of_order" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The error is on the run's field and its message names the stop that breaks the order.
	for name, want := range map[string]struct{ field, text string }{
		"pickup back after a gap":    {"pickupArrival", "stop 3 (S) is at 07:14"},
		"drop forward, then back":    {"dropArrival", "stop 3 (S) is at 15:05"},
		"drop reverse, then forward": {"dropArrival", "stop 3 (S) is at 15:40"},
		"drop forward after a gap":   {"dropArrival", "stop 5 (S) is at 15:25"},
		"drop stops overlap":         {"dropArrival", "stop 2 (S), 15:05 to 15:20"},
	} {
		var fe crud.FieldErrors
		if err := routestops.TimesInOrder(bad[name]); !errors.As(err, &fe) || fe[0].Field != want.field || !strings.Contains(fe[0].Message, want.text) {
			t.Errorf("%s: message = %+v", name, fe)
		}
	}
}
