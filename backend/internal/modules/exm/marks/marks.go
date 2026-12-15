// Package marks holds the rules marks share across the exm module (founder answer A-30 d): maximum marks are whole
// numbers, while passing marks (and, later, marks entered and results) may be half marks, with up to two decimals.
package marks

import (
	"fmt"
	"math"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// MaxMarks is the highest maximum an examination or entrance exam may have.
const MaxMarks = 1000

// Passing checks passing marks against the maximum: between 0 and maxMarks, at most two decimals. It returns the value
// rounded to exactly two decimals (so 32.5 stays 32.5 and float noise such as 32.499999999 is removed) and adds field
// errors under field otherwise.
func Passing(errs *crud.FieldErrors, field string, v float64, maxMarks int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > MaxMarks {
		errs.Add(field, "out_of_range", fmt.Sprintf("Passing marks must be between 0 and %d.", MaxMarks))
		return v
	}
	c := v * 100
	if math.Abs(c-math.Round(c)) > 1e-6 {
		errs.Add(field, "too_precise", "Passing marks can have at most two decimals, for example 32.5.")
		return v
	}
	v = math.Round(c) / 100
	if v > float64(maxMarks) {
		errs.Add(field, "above_max", "Passing marks cannot be more than the maximum marks.")
	}
	return v
}

// Entered checks marks a student scored against the examination's maximum: between 0 and maxMarks, at most two
// decimals (half marks, A-30 d). It returns the value rounded to two decimals and adds field errors under field otherwise.
func Entered(errs *crud.FieldErrors, field string, v float64, maxMarks int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > MaxMarks {
		errs.Add(field, "out_of_range", fmt.Sprintf("Marks must be between 0 and %d.", MaxMarks))
		return v
	}
	c := v * 100
	if math.Abs(c-math.Round(c)) > 1e-6 {
		errs.Add(field, "too_precise", "Marks can have at most two decimals, for example 32.5.")
		return v
	}
	v = math.Round(c) / 100
	if v > float64(maxMarks) {
		errs.Add(field, "above_max", fmt.Sprintf("Marks cannot be more than the maximum of %d.", maxMarks))
	}
	return v
}
