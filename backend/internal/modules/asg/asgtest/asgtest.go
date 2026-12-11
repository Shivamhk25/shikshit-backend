// Package asgtest arranges the academic data the assignment service tests need, in institute alpha of a modtest
// fixture: one year, Class 5 section A, a subject and one student enrolled there.
package asgtest

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/modtest"
)

// World is what Arrange created (ids).
type World struct{ Year, Mapping, Subject, Student string }

// Arrange inserts the data through the owner pool and returns the ids.
func Arrange(t *testing.T, f modtest.Fixture) World {
	t.Helper()
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := f.Admin.QueryRow(t.Context(), sql+" RETURNING id::text", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	tn := f.Alpha.ID
	var w World
	w.Year = one(`INSERT INTO academic_years (tenant_id, code, name, start_date, end_date) VALUES ($1, 'Y1', 'Year 1', '2026-04-01', '2027-03-31')`, tn)
	class := one(`INSERT INTO classes (tenant_id, code, name) VALUES ($1, 'V', 'Class 5')`, tn)
	sec := one(`INSERT INTO sections (tenant_id, code, name) VALUES ($1, 'A', 'Section A')`, tn)
	w.Mapping = one(`INSERT INTO class_section_mappings (tenant_id, year_id, class_id, section_id) VALUES ($1, $2, $3, $4)`, tn, w.Year, class, sec)
	w.Subject = one(`INSERT INTO subjects (tenant_id, code, name, category, area, credits) VALUES ($1, 'MATH', 'Mathematics', 'core', 'mathematics', 0)`, tn)
	w.Student = one(`INSERT INTO students (tenant_id, registration_code, first_name, gender, date_of_birth) VALUES ($1, 'R-1', 'Asha', 'female', '2015-06-01')`, tn)
	one(`INSERT INTO student_enrollments (tenant_id, student_id, year_id, class_id, section_id) VALUES ($1, $2, $3, $4, $5)`, tn, w.Student, w.Year, class, sec)
	return w
}
