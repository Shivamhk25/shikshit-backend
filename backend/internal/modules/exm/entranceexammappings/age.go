package entranceexammappings

import (
	"errors"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// MaxAgeMonths is the largest age a mapping may ask for: 30 years, the oldest date of birth the school accepts.
const MaxAgeMonths = 360

const (
	ageOrderMessage = "The oldest age cannot be below the youngest age."
	ageDateMessage  = "Give the date the age is measured on, or no age at all."
)

// checkAge validates a mapping's age criteria: each age is 0 to 360 whole months, the youngest is not above the
// oldest, and the date the age is measured on is given exactly when an age is (a date with no age would mean nothing).
func checkAge(errs *crud.FieldErrors, in Input) {
	for _, a := range []struct {
		field string
		v     *int
	}{{"minAgeMonths", in.MinAgeMonths}, {"maxAgeMonths", in.MaxAgeMonths}} {
		if a.v != nil && (*a.v < 0 || *a.v > MaxAgeMonths) {
			errs.Add(a.field, "out_of_range", "An age must be between 0 and 360 months.")
		}
	}
	if in.MinAgeMonths != nil && in.MaxAgeMonths != nil && *in.MaxAgeMonths < *in.MinAgeMonths {
		errs.Add("maxAgeMonths", "below_min", ageOrderMessage)
	}
	hasAge := in.MinAgeMonths != nil || in.MaxAgeMonths != nil
	switch {
	case hasAge && in.AgeOnDate == nil:
		errs.Add("ageOnDate", "required", ageDateMessage)
	case !hasAge && in.AgeOnDate != nil:
		errs.Add("ageOnDate", "without_age", "Give a youngest or oldest age, or leave the date empty.")
	case in.AgeOnDate != nil:
		if _, err := time.Parse(time.DateOnly, *in.AgeOnDate); err != nil {
			errs.Add("ageOnDate", "invalid_date", "Enter the date as YYYY-MM-DD.")
		}
	}
}

// AgeCriteria is the age part of a mapping: who may register for the class's entrance exam.
type AgeCriteria struct {
	MinAgeMonths, MaxAgeMonths *int
	AgeOnDate                  *string // YYYY-MM-DD
}

// Criteria returns the mapping's age criteria.
func (m Mapping) Criteria() AgeCriteria {
	return AgeCriteria{MinAgeMonths: m.MinAgeMonths, MaxAgeMonths: m.MaxAgeMonths, AgeOnDate: m.AgeOnDate}
}

// AgeInMonths is the number of whole months completed between a date of birth and a later date. Both are calendar
// dates in India (YYYY-MM-DD, no time of day, so no time zone can shift them). A month is completed when the day of
// the month reaches the day of birth; a child born on the 29th, 30th or 31st completes a month on the 1st of the next
// month when the month is shorter, and a child born on 29 February completes a year on 1 March in other years. This
// is how PostgreSQL's age() counts, so a query and this function agree. Before the birth the result is negative.
func AgeInMonths(dateOfBirth, on time.Time) int {
	by, bm, bd := dateOfBirth.Date()
	oy, om, od := on.Date()
	months := (oy-by)*12 + int(om-bm)
	switch {
	case months > 0 && od < bd:
		months--
	case months < 0 && od > bd:
		months++
	}
	return months
}

// ErrInvalidDate is returned when a date is not YYYY-MM-DD.
var ErrInvalidDate = errors.New("date is not YYYY-MM-DD")

// MeetsAgeCriteria says whether an applicant born on dateOfBirth (YYYY-MM-DD) may take the entrance exam of a mapping
// with these criteria: their age in whole completed months on AgeOnDate is at least MinAgeMonths and at most
// MaxAgeMonths, each when given. No criteria means everyone qualifies. A child not yet born on AgeOnDate never does.
//
// EXM-09 (candidates, not built) will use this. Founder answer A-34 (d): rejected or withdrawn registrations are not
// candidates, whatever their age.
func MeetsAgeCriteria(dateOfBirth string, c AgeCriteria) (bool, error) {
	if c.MinAgeMonths == nil && c.MaxAgeMonths == nil {
		return true, nil
	}
	if c.AgeOnDate == nil {
		return false, ErrInvalidDate
	}
	dob, err := time.Parse(time.DateOnly, dateOfBirth)
	if err != nil {
		return false, ErrInvalidDate
	}
	on, err := time.Parse(time.DateOnly, *c.AgeOnDate)
	if err != nil {
		return false, ErrInvalidDate
	}
	if on.Before(dob) {
		return false, nil
	}
	age := AgeInMonths(dob, on)
	if c.MinAgeMonths != nil && age < *c.MinAgeMonths {
		return false, nil
	}
	if c.MaxAgeMonths != nil && age > *c.MaxAgeMonths {
		return false, nil
	}
	return true, nil
}
