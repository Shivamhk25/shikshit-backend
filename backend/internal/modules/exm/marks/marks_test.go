package marks

import (
	"math"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// TestPassingMarksAllowHalfMarksWithAtMostTwoDecimals: founder answer A-30 (d).
func TestPassingMarksAllowHalfMarksWithAtMostTwoDecimals(t *testing.T) {
	for _, c := range []struct {
		v    float64
		max  int
		want string // the error code, "" when accepted
	}{
		{0, 40, ""}, {13, 40, ""}, {32.5, 40, ""}, {32.25, 40, ""}, {0.01, 1, ""}, {40, 40, ""}, {1000, 1000, ""},
		{32.555, 40, "too_precise"}, {0.001, 40, "too_precise"}, {32.125, 40, "too_precise"},
		{40.5, 40, "above_max"}, {40.01, 40, "above_max"},
		{-0.5, 40, "out_of_range"}, {1000.5, 1000, "out_of_range"}, {math.NaN(), 40, "out_of_range"}, {math.Inf(1), 40, "out_of_range"},
	} {
		var errs crud.FieldErrors
		got := Passing(&errs, "passingMarks", c.v, c.max)
		code := ""
		if len(errs) > 0 {
			code = errs[0].Code
			if errs[0].Field != "passingMarks" {
				t.Errorf("%v: field = %q", c.v, errs[0].Field)
			}
		}
		if code != c.want {
			t.Errorf("Passing(%v, max %d) error = %q, want %q", c.v, c.max, code, c.want)
		}
		if c.want == "" && got != c.v {
			t.Errorf("Passing(%v) = %v, want the same value", c.v, got)
		}
	}
	// float noise from a client is cleaned up, not refused
	var errs crud.FieldErrors
	if got := Passing(&errs, "passingMarks", 0.1+0.2, 40); len(errs) != 0 || got != 0.3 {
		t.Errorf("0.1+0.2 = %v %v", got, errs)
	}
}
