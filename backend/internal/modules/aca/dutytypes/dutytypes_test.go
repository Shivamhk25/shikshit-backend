package dutytypes_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutytypes"
)

func s(v string) *string { return &v }

func TestDutyTypeRules(t *testing.T) {
	ok, err := dutytypes.Normalise(dutytypes.Input{Code: " GATE ", Name: " Gate duty ", StaffType: "any", StartTime: s("07:30"), EndTime: s("08:00"), StaffNeeded: 2})
	if err != nil || ok.Code != "GATE" || ok.Name != "Gate duty" || ok.Status != "active" {
		t.Fatalf("%+v %v", ok, err)
	}
	if _, err := dutytypes.Normalise(dutytypes.Input{Code: "LUNCH", Name: "Lunch", StaffType: "teaching", StaffNeeded: 1}); err != nil {
		t.Errorf("a type without times: %v", err)
	}
	for name, in := range map[string]dutytypes.Input{
		"start without end": {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, StartTime: s("08:00")},
		"end without start": {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, EndTime: s("08:00")},
		"end before start":  {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, StartTime: s("09:00"), EndTime: s("08:00")},
		"end equals start":  {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, StartTime: s("09:00"), EndTime: s("09:00")},
		"not a time":        {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, StartTime: s("9am"), EndTime: s("10:00")},
		"hour 24":           {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, StartTime: s("08:00"), EndTime: s("24:00")},
		"no staff needed":   {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 0},
		"too many staff":    {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 101},
		"unknown staff":     {Code: "D", Name: "x", StaffType: "everyone", StaffNeeded: 1},
		"no code":           {Name: "x", StaffType: "any", StaffNeeded: 1},
		"no name":           {Code: "D", StaffType: "any", StaffNeeded: 1},
		"bad status":        {Code: "D", Name: "x", StaffType: "any", StaffNeeded: 1, Status: "closed"},
	} {
		if _, err := dutytypes.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
