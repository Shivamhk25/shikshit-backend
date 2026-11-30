// Package attinsights implements ATT-06 Attendance Insights: read-only figures over the marks saved by ATT-01, limited to
// the caller's class sections when their grant is.
package attinsights

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// MaxDays is the longest range one request may cover.
const MaxDays = 92

// Query is what the caller asks for.
type Query struct {
	YearID, From, To, ClassID, SectionID string
	Threshold                            int
}

// Counts are marks by category.
type Counts struct{ Present, Absent, Late, Excused, HalfDay, Holiday, Total int }

// Rate is the attendance rate in percent with one decimal, or nil when nothing counts.
func (c Counts) Rate() *float64 {
	den := c.Total - c.Holiday
	if den <= 0 {
		return nil
	}
	r := math.Round(float64(2*(c.Present+c.Late)+c.HalfDay)/float64(2*den)*1000) / 10
	return &r
}

func (c *Counts) add(category string, n int) {
	switch category {
	case "present":
		c.Present += n
	case "absent":
		c.Absent += n
	case "late":
		c.Late += n
	case "excused":
		c.Excused += n
	case "half_day":
		c.HalfDay += n
	case "holiday":
		c.Holiday += n
	}
	c.Total += n
}

// Day is one day of the trend.
type Day struct {
	Date   string
	Counts Counts
}

// Student is an absentee or a defaulter.
type Student struct {
	StudentID, Name, RegistrationCode, ClassName, SectionName, StatusName string
	Rate                                                                  float64
	Days                                                                  int
}

// Result is what the screen shows.
type Result struct {
	From, To              string
	Threshold, Registers  int
	Counts                Counts
	Trend                 []Day
	Absentees, Defaulters []Student
}

// Service computes the figures.
type Service struct{ DB tenancy.Beginner }

// base is the rows every figure is computed from: the live entries of live registers in the range, narrowed by the
// filters and by the caller's class sections. $1 year, $2 from, $3 to, $4 class, $5 section, $6 section-mapping ids.
const base = `FROM attendance_entries en
	JOIN attendance_registers r ON r.tenant_id = en.tenant_id AND r.id = en.register_id AND r.deleted_at IS NULL
	JOIN attendance_statuses st ON st.tenant_id = en.tenant_id AND st.id = en.status_id
	JOIN students s ON s.tenant_id = en.tenant_id AND s.id = en.student_id AND s.deleted_at IS NULL
	WHERE r.year_id::text = $1 AND r.attendance_date BETWEEN $2::date AND $3::date
	AND ($4 = '' OR r.class_id::text = $4) AND ($5 = '' OR r.section_id::text = $5)
	AND ($6::text[] IS NULL OR EXISTS (SELECT 1 FROM class_section_mappings m WHERE m.tenant_id = r.tenant_id AND m.year_id = r.year_id
		AND m.class_id = r.class_id AND m.section_id = r.section_id AND m.deleted_at IS NULL AND m.id::text = ANY($6)))`

func normalise(q Query) (Query, error) {
	var fe crud.FieldErrors
	from, e1 := time.Parse("2006-01-02", q.From)
	to, e2 := time.Parse("2006-01-02", q.To)
	if e1 != nil {
		fe.Add("from", "invalid_date", "Enter the start date as YYYY-MM-DD.")
	}
	if e2 != nil {
		fe.Add("to", "invalid_date", "Enter the end date as YYYY-MM-DD.")
	}
	if e1 == nil && e2 == nil {
		if to.Before(from) {
			fe.Add("to", "before_from", "The end date cannot be before the start date.")
		} else if to.Sub(from) > (MaxDays-1)*24*time.Hour {
			fe.Add("to", "range_too_long", "Choose at most 92 days.")
		}
	}
	if q.Threshold == 0 {
		q.Threshold = 75
	}
	if q.Threshold < 1 || q.Threshold > 100 {
		fe.Add("threshold", "out_of_range", "Enter a threshold between 1 and 100.")
	}
	return q, fe.OrNil()
}

// Get computes the figures for the query.
func (s Service) Get(ctx context.Context, q Query) (Result, error) {
	q, err := normalise(q)
	if err != nil {
		return Result{}, err
	}
	var sections []string // nil = the whole institute
	if ids, limited := scope.ClassSections(ctx); limited {
		sections = append([]string{}, ids...)
	}
	out := Result{From: q.From, To: q.To, Threshold: q.Threshold, Trend: []Day{}, Absentees: []Student{}, Defaulters: []Student{}}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		start, end, err := yearcheck.Dates(ctx, tx, q.YearID)
		if err != nil {
			return err
		}
		if q.From < start || q.To > end {
			return crud.FieldErrors{{Field: "from", Code: "outside_year", Message: "The dates must be inside the academic year (" + start + " to " + end + ")."}}
		}
		args := []any{q.YearID, q.From, q.To, q.ClassID, q.SectionID, sections}
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT r.id) `+base, args...).Scan(&out.Registers); err != nil {
			return err
		}
		if err := trend(ctx, tx, args, &out); err != nil {
			return err
		}
		if err := absentees(ctx, tx, args, &out); err != nil {
			return err
		}
		return defaulters(ctx, tx, args, q.Threshold, &out)
	})
	return out, err
}

func trend(ctx context.Context, tx pgx.Tx, args []any, out *Result) error {
	rows, err := tx.Query(ctx, `SELECT r.attendance_date::text, st.category, count(*) `+base+` GROUP BY 1, 2 ORDER BY 1`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var date, cat string
		var n int
		if err := rows.Scan(&date, &cat, &n); err != nil {
			return err
		}
		if len(out.Trend) == 0 || out.Trend[len(out.Trend)-1].Date != date {
			out.Trend = append(out.Trend, Day{Date: date})
		}
		out.Trend[len(out.Trend)-1].Counts.add(cat, n)
		out.Counts.add(cat, n)
	}
	return rows.Err()
}

const who = `s.id::text, btrim(s.first_name || ' ' || COALESCE(s.last_name, '')), s.registration_code,
	(SELECT c.name FROM classes c WHERE c.tenant_id = r.tenant_id AND c.id = r.class_id),
	(SELECT x.name FROM sections x WHERE x.tenant_id = r.tenant_id AND x.id = r.section_id)`

func absentees(ctx context.Context, tx pgx.Tx, args []any, out *Result) error {
	rows, err := tx.Query(ctx, `SELECT `+who+`, st.name `+base+` AND st.category = 'absent' AND r.attendance_date = $3::date ORDER BY 4, 5, 2 LIMIT 200`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var st Student
		if err := rows.Scan(&st.StudentID, &st.Name, &st.RegistrationCode, &st.ClassName, &st.SectionName, &st.StatusName); err != nil {
			return err
		}
		out.Absentees = append(out.Absentees, st)
	}
	return rows.Err()
}

func defaulters(ctx context.Context, tx pgx.Tx, args []any, threshold int, out *Result) error {
	rows, err := tx.Query(ctx, `SELECT id, name, code, class_name, section_name, rate, days FROM (
		SELECT s.id::text AS id, max(btrim(s.first_name || ' ' || COALESCE(s.last_name, ''))) AS name, max(s.registration_code) AS code,
			max((SELECT c.name FROM classes c WHERE c.tenant_id = r.tenant_id AND c.id = r.class_id)) AS class_name,
			max((SELECT x.name FROM sections x WHERE x.tenant_id = r.tenant_id AND x.id = r.section_id)) AS section_name,
			round(100.0 * (2 * count(*) FILTER (WHERE st.category IN ('present', 'late')) + count(*) FILTER (WHERE st.category = 'half_day'))
				/ (2 * count(*) FILTER (WHERE st.category <> 'holiday')), 1)::float8 AS rate,
			count(*) FILTER (WHERE st.category <> 'holiday')::int AS days
		`+base+` GROUP BY s.id HAVING count(*) FILTER (WHERE st.category <> 'holiday') > 0) x
		WHERE rate < $7 ORDER BY rate, name LIMIT 50`, append(args, threshold)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var st Student
		if err := rows.Scan(&st.StudentID, &st.Name, &st.RegistrationCode, &st.ClassName, &st.SectionName, &st.Rate, &st.Days); err != nil {
			return err
		}
		out.Defaulters = append(out.Defaulters, st)
	}
	return rows.Err()
}
