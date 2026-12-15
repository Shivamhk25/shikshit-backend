package dutyassignments_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutyassignments"
)

func s(v string) *string { return &v }

const id = "6f1c2f0e-3b7a-4f6e-9d55-0d1c3b2a1e10"

func TestAssignmentRules(t *testing.T) {
	ok, err := dutyassignments.Normalise(dutyassignments.Input{DutyDate: " 2026-06-01 ", DutyTypeID: id, StaffUserID: id, StartTime: s("07:30"), EndTime: s("08:00"), Remarks: s("  ")})
	if err != nil || ok.DutyDate != "2026-06-01" || ok.Status != "scheduled" || ok.Remarks != nil {
		t.Fatalf("%+v %v", ok, err)
	}
	base := func(f func(*dutyassignments.Input)) dutyassignments.Input {
		in := dutyassignments.Input{DutyDate: "2026-06-01", DutyTypeID: id, StaffUserID: id}
		f(&in)
		return in
	}
	for name, in := range map[string]dutyassignments.Input{
		"no date":            base(func(i *dutyassignments.Input) { i.DutyDate = "" }),
		"not a date":         base(func(i *dutyassignments.Input) { i.DutyDate = "2026-02-30" }),
		"no duty type":       base(func(i *dutyassignments.Input) { i.DutyTypeID = "" }),
		"nobody on duty":     base(func(i *dutyassignments.Input) { i.StaffUserID = " " }),
		"ends before starts": base(func(i *dutyassignments.Input) { i.StartTime, i.EndTime = s("09:00"), s("08:59") }),
		"end only":           base(func(i *dutyassignments.Input) { i.EndTime = s("09:00") }),
		"remarks too long":   base(func(i *dutyassignments.Input) { r := string(make([]byte, 501)); i.Remarks = &r }),
		"unknown status":     base(func(i *dutyassignments.Input) { i.Status = "pending" }),
	} {
		if _, err := dutyassignments.Normalise(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
