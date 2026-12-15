package transportstops_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/transportstops"
)

func f64(v float64) *float64 { return &v }

func TestStopRules(t *testing.T) {
	ok, err := transportstops.Normalise(transportstops.Input{Code: " S1 ", Name: " Gandhi Chowk ", Latitude: f64(19.07), Longitude: f64(72.87)})
	if err != nil || ok.Code != "S1" || ok.Name != "Gandhi Chowk" || ok.Status != "active" {
		t.Fatalf("%+v %v", ok, err)
	}
	if _, err := transportstops.Normalise(transportstops.Input{Code: "S2", Name: "No map"}); err != nil {
		t.Errorf("a stop without a position: %v", err)
	}
	for name, in := range map[string]transportstops.Input{
		"lat without long": {Code: "S", Name: "x", Latitude: f64(10)},
		"long without lat": {Code: "S", Name: "x", Longitude: f64(10)},
		"lat too big":      {Code: "S", Name: "x", Latitude: f64(91), Longitude: f64(0)},
		"long too small":   {Code: "S", Name: "x", Latitude: f64(0), Longitude: f64(-181)},
		"no code":          {Name: "x"},
		"no name":          {Code: "S"},
		"bad status":       {Code: "S", Name: "x", Status: "closed"},
	} {
		if _, err := transportstops.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
