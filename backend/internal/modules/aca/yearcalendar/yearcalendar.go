// Package yearcalendar implements ACA-02 Academic Year Calendar: one dated list of the terms, holidays, exams and
// events of an academic year. It only reads; the entries are edited in their own modules.
package yearcalendar

import (
	"context"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Kinds an entry can have. An exam is a calendar event of type "exam".
var Kinds = []string{"term", "holiday", "event", "exam"}

// Query is what the caller asks for. Month is "YYYY-MM" or empty for the whole year.
type Query struct {
	YearID, Month, Kind string
	Page, Size          int
}

// Entry is one dated line of the calendar.
type Entry struct {
	Kind, ID, Title, StartDate, EndDate string
	Subtype                             *string
}

// Counts are the entries of the window by kind, over all pages.
type Counts struct{ Terms, Holidays, Events, Exams int }

// Result is one page of the calendar.
type Result struct {
	YearName, YearStart, YearEnd, From, To string
	Counts                                 Counts
	Items                                  []Entry
	Page, Size, Total                      int
}

// Service reads the calendar.
type Service struct{ DB tenancy.Beginner }

var monthRE = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// entries is the three sources as one set of rows. $1 year, $2 window start, $3 window end. Only live terms and active,
// live holidays and events count; an entry is in the window when it overlaps it.
const entries = `SELECT * FROM (
	SELECT 'term' AS kind, id, title, NULL::text AS subtype, start_date, end_date
		FROM academic_terms WHERE year_id::text = $1 AND deleted_at IS NULL
	UNION ALL
	SELECT 'holiday', id, title, holiday_type, start_date, end_date
		FROM holidays WHERE year_id::text = $1 AND deleted_at IS NULL AND status = 'active'
	UNION ALL
	SELECT CASE WHEN event_type = 'exam' THEN 'exam' ELSE 'event' END, id, title, event_type, start_date, end_date
		FROM calendar_events WHERE year_id::text = $1 AND deleted_at IS NULL AND status = 'active'
) e WHERE e.start_date <= $3::date AND e.end_date >= $2::date`

func normalise(q Query) (Query, error) {
	var fe crud.FieldErrors
	if q.Page == 0 {
		q.Page = 1
	}
	if q.Size == 0 {
		q.Size = crud.DefaultSize
	}
	if q.Page < 1 {
		fe.Add("page", "invalid_page", "Page must be 1 or more.")
	}
	if q.Size < 1 || q.Size > crud.MaxSize {
		fe.Add("pageSize", "invalid_size", "Page size must be between 1 and 200.")
	}
	if !uuidRE.MatchString(q.YearID) {
		fe.Add("yearId", "required", "Choose an academic year.")
	}
	if q.Month != "" && !monthRE.MatchString(q.Month) {
		fe.Add("month", "invalid", "Give the month as YYYY-MM.")
	}
	if q.Kind != "" {
		fe.Choice("kind", q.Kind, Kinds...)
	}
	return q, fe.OrNil()
}

// Get returns one page of the calendar of the year, or of one month of it.
func (s Service) Get(ctx context.Context, q Query) (Result, error) {
	q, err := normalise(q)
	if err != nil {
		return Result{}, err
	}
	out := Result{Items: []Entry{}, Page: q.Page, Size: q.Size}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT name FROM academic_years WHERE id::text = $1 AND deleted_at IS NULL`, q.YearID).Scan(&out.YearName); err == pgx.ErrNoRows {
			var fe crud.FieldErrors
			fe.Add("yearId", "not_found", "This academic year does not exist.")
			return fe
		} else if err != nil {
			return err
		}
		if out.YearStart, out.YearEnd, err = yearcheck.Dates(ctx, tx, q.YearID); err != nil {
			return err
		}
		out.From, out.To = out.YearStart, out.YearEnd
		if q.Month != "" {
			first, _ := time.Parse("2006-01", q.Month) // matched monthRE
			out.From, out.To = first.Format(crud.DateLayout), first.AddDate(0, 1, -1).Format(crud.DateLayout)
			if out.To < out.YearStart || out.From > out.YearEnd {
				var fe crud.FieldErrors
				fe.Add("month", "outside_year", "The month does not overlap the academic year ("+out.YearStart+" to "+out.YearEnd+").")
				return fe
			}
		}
		rows, err := tx.Query(ctx, `SELECT kind, count(*) FROM (`+entries+`) c GROUP BY kind`, q.YearID, out.From, out.To)
		if err != nil {
			return err
		}
		for rows.Next() {
			var kind string
			var n int
			if err := rows.Scan(&kind, &n); err != nil {
				rows.Close()
				return err
			}
			switch kind {
			case "term":
				out.Counts.Terms = n
			case "holiday":
				out.Counts.Holidays = n
			case "exam":
				out.Counts.Exams = n
			default:
				out.Counts.Events = n
			}
			if q.Kind == "" || q.Kind == kind {
				out.Total += n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		list, err := tx.Query(ctx, `SELECT kind, id::text, title, subtype, start_date::text, end_date::text FROM (`+entries+`) l
			WHERE $4 = '' OR kind = $4 ORDER BY start_date, end_date, kind, lower(title), id LIMIT $5 OFFSET $6`,
			q.YearID, out.From, out.To, q.Kind, q.Size, (q.Page-1)*q.Size)
		if err != nil {
			return err
		}
		defer list.Close()
		for list.Next() {
			var e Entry
			if err := list.Scan(&e.Kind, &e.ID, &e.Title, &e.Subtype, &e.StartDate, &e.EndDate); err != nil {
				return err
			}
			out.Items = append(out.Items, e)
		}
		return list.Err()
	})
	return out, err
}
