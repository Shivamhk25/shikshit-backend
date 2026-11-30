package asginsights

import "testing"

func TestRatesAreTruncatedBasisPointsAndNilWithoutABase(t *testing.T) {
	if f := (Figures{}); f.SubmissionBp() != nil || f.AverageScoreBp() != nil {
		t.Errorf("empty figures give rates")
	}
	// 2 of 3 = 6666.67 bp, truncated; scores 0.8 and 0.55 average 0.675
	f := Figures{Recipients: 3, Submitted: 2, Scored: 2, scoreSum: 0.8 + 0.55}
	if s, a := f.SubmissionBp(), f.AverageScoreBp(); s == nil || *s != 6666 || a == nil || *a != 6750 {
		t.Errorf("rates = %v %v", s, a)
	}
	var sum Figures
	sum.add(f)
	sum.add(Figures{Assignments: 1, Recipients: 1, Submitted: 1, Late: 1, PendingReview: 1})
	if sum.Recipients != 4 || sum.Submitted != 3 || sum.Late != 1 || sum.PendingReview != 1 || sum.Scored != 2 || *sum.AverageScoreBp() != 6750 {
		t.Errorf("sum = %+v", sum)
	}
}

func TestDatesAreChecked(t *testing.T) {
	for name, q := range map[string]Query{
		"bad from":       {From: "2026-13-01"},
		"bad to":         {To: "tomorrow"},
		"to before from": {From: "2026-06-02", To: "2026-06-01"},
	} {
		if normalise(q) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, q := range []Query{{}, {From: "2026-06-01"}, {To: "2026-06-01"}, {From: "2026-06-01", To: "2026-06-01"}} {
		if err := normalise(q); err != nil {
			t.Errorf("%+v refused: %v", q, err)
		}
	}
}
