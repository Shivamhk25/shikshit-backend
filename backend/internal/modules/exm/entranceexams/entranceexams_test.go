package entranceexams

import (
	"errors"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

func TestNormaliseChecksTimesAndMarks(t *testing.T) {
	ok := Input{YearID: "6f1c2a52-6b0e-4d55-9a3e-3c8d1d8f0a11", Title: " Admission test ", ExamDate: "2027-01-16", StartTime: "09:30", EndTime: "11:00", MaxMarks: 50, PassingMarks: 20}
	in, err := Normalise(ok)
	if err != nil || in.Title != "Admission test" {
		t.Fatalf("valid input = %+v, %v", in, err)
	}
	edge := ok
	edge.PassingMarks, edge.MaxMarks = 50, 50
	if _, err := Normalise(edge); err != nil {
		t.Errorf("passing equal to maximum refused: %v", err)
	}
	half := ok
	half.PassingMarks = 32.5 // founder answer A-30 (d): half marks
	if in, err := Normalise(half); err != nil || in.PassingMarks != 32.5 {
		t.Errorf("half marks = %v, %v", in.PassingMarks, err)
	}
	for name, c := range map[string]struct {
		change func(*Input)
		field  string
		code   string
	}{
		"end before start":      {func(i *Input) { i.EndTime = "09:00" }, "endTime", "before_start"},
		"end equals start":      {func(i *Input) { i.EndTime = "09:30" }, "endTime", "before_start"},
		"no start":              {func(i *Input) { i.StartTime = "" }, "startTime", "invalid_time"},
		"hour 24":               {func(i *Input) { i.EndTime = "24:00" }, "endTime", "invalid_time"},
		"passing above maximum": {func(i *Input) { i.PassingMarks = 51 }, "passingMarks", "above_max"},
		"negative passing":      {func(i *Input) { i.PassingMarks = -1 }, "passingMarks", "out_of_range"},
		"three decimals":        {func(i *Input) { i.PassingMarks = 32.555 }, "passingMarks", "too_precise"},
		"half above maximum":    {func(i *Input) { i.PassingMarks = 50.5 }, "passingMarks", "above_max"},
		"no maximum":            {func(i *Input) { i.MaxMarks, i.PassingMarks = 0, 0 }, "maxMarks", "out_of_range"},
		"maximum too high":      {func(i *Input) { i.MaxMarks = MaxMarks + 1 }, "maxMarks", "out_of_range"},
		"bad date":              {func(i *Input) { i.ExamDate = "16/01/2027" }, "examDate", "invalid_date"},
		"no year":               {func(i *Input) { i.YearID = "" }, "yearId", "required"},
		"blank title":           {func(i *Input) { i.Title = "  " }, "title", "required"},
	} {
		in := ok
		c.change(&in)
		_, err := Normalise(in)
		var fe crud.FieldErrors
		if !errors.As(err, &fe) || !has(fe, c.field, c.code) {
			t.Errorf("%s: want %s %s, got %v", name, c.field, c.code, err)
		}
	}
}

func has(fe crud.FieldErrors, field, code string) bool {
	for _, e := range fe {
		if e.Field == field && strings.EqualFold(e.Code, code) {
			return true
		}
	}
	return false
}
