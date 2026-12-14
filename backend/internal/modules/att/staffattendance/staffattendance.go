// Package staffattendance implements ATT-05 Staff Attendance: the day sheet of all staff, the bulk mark and the
// monthly summary. Staff are active institute users not linked to a guardian or a student. It is HR data: every read
// goes to data_access_log, every created or changed mark to audit_log with its status before and after.
package staffattendance

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// MaxRows is the most marks one save accepts.
const MaxRows = 500

// Statuses are the marks a staff member can have for a day.
var Statuses = []string{"present", "late", "absent", "half_day", "on_leave", "official_duty"}

// ErrEditRequired is returned when a save would change an existing mark and the caller may only create.
var ErrEditRequired = fmt.Errorf("staffattendance: changing an existing mark needs edit")

// Rights are what the caller's permissions allow; the API fills them in.
type Rights struct{ Edit, Notes bool }

// Filter narrows the staff listed.
type Filter struct{ RoleID, Q string }

// Counters count the listed staff by mark.
type Counters struct{ Everybody, NotMarked, Present, Late, Absent, HalfDay, OnLeave, OfficialDuty int }

// Item is one staff member with their mark for the day.
type Item struct {
	UserID, Name, Username string
	Roles                  []string
	Status, Note           *string
	MarkedBy               *string
	MarkedAt               *time.Time
}

// Day is the sheet of one day.
type Day struct {
	Date         string
	NotesVisible bool
	Counters     Counters
	Items        []Item
}

// Row is one staff member's mark in a save.
type Row struct {
	UserID, Status string
	Note           *string
}

// Result says what a save did.
type Result struct{ Created, Updated, Unchanged int }

// SummaryItem is one staff member's marks counted over a month.
type SummaryItem struct {
	UserID, Name, Username                                        string
	Roles                                                         []string
	Marked, Present, Late, Absent, HalfDay, OnLeave, OfficialDuty int
}

// Summary is the month.
type Summary struct {
	Month string
	Items []SummaryItem
}

// Service reads and saves staff attendance.
type Service struct{ DB tenancy.Beginner }

func validStatus(s string) bool {
	for _, v := range Statuses {
		if v == s {
			return true
		}
	}
	return false
}

func parseDate(v string) (string, error) {
	v = strings.TrimSpace(v)
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return "", crud.FieldErrors{{Field: "date", Code: "invalid_date", Message: "Enter the date as YYYY-MM-DD."}}
	}
	return v, nil
}

// staffCTE lists the staff in scope of a filter: $1 role id (” for any), $2 search text (” for any).
const staffCTE = `WITH staff AS (
	SELECT u.id, u.display_name, u.username::text AS username,
		COALESCE((SELECT array_agg(r.name ORDER BY r.name) FROM user_roles ur JOIN roles r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id
			WHERE ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND r.deleted_at IS NULL), '{}') AS roles
	FROM users u
	WHERE u.deleted_at IS NULL AND u.status = 'active' AND COALESCE(u.person_type, 'staff') = 'staff'
	  AND ($1 = '' OR EXISTS (SELECT 1 FROM user_roles ur WHERE ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.role_id::text = $1))
	  AND ($2 = '' OR u.display_name ILIKE '%' || $2 || '%' OR u.username::text ILIKE '%' || $2 || '%'))`

// logRead writes the read of HR data to data_access_log inside tx.
func logRead(ctx context.Context, tx pgx.Tx, a audit.Actor, resourceID string, fields []string) error {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return tenancy.ErrNoTenant
	}
	_, err := tx.Exec(ctx, `INSERT INTO data_access_log (tenant_id, user_id, resource_type, resource_id, fields, request_id)
		VALUES ($1, $2::uuid, 'staff_attendance', $3, $4, NULLIF($5, ''))`, t.ID, a.UserID, resourceID, fields, a.RequestID)
	return err
}

func cleanFilter(f Filter) (Filter, error) {
	f.RoleID, f.Q = strings.TrimSpace(f.RoleID), strings.TrimSpace(f.Q)
	if len([]rune(f.Q)) > 100 {
		return f, crud.FieldErrors{{Field: "q", Code: "too_long", Message: "Search text can be at most 100 characters."}}
	}
	return f, nil
}

// GetDay returns the day sheet. The note text comes back only when r.Notes is set.
func (s Service) GetDay(ctx context.Context, a audit.Actor, date string, f Filter, r Rights) (Day, error) {
	date, err := parseDate(date)
	if err != nil {
		return Day{}, err
	}
	if f, err = cleanFilter(f); err != nil {
		return Day{}, err
	}
	out := Day{Date: date, NotesVisible: r.Notes, Items: []Item{}}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, staffCTE+`
			SELECT s.id::text, s.display_name, s.username, s.roles, e.status, e.note, mb.display_name, e.updated_at
			FROM staff s
			LEFT JOIN staff_attendance_entries e ON e.user_id = s.id AND e.attendance_date = $3::date
			LEFT JOIN users mb ON mb.tenant_id = e.tenant_id AND mb.id = e.marked_by
			ORDER BY lower(s.display_name), s.id`, f.RoleID, f.Q, date)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it Item
			if err := rows.Scan(&it.UserID, &it.Name, &it.Username, &it.Roles, &it.Status, &it.Note, &it.MarkedBy, &it.MarkedAt); err != nil {
				return err
			}
			if !r.Notes {
				it.Note = nil
			}
			out.Counters.Everybody++
			switch {
			case it.Status == nil:
				out.Counters.NotMarked++
			case *it.Status == "present":
				out.Counters.Present++
			case *it.Status == "late":
				out.Counters.Late++
			case *it.Status == "absent":
				out.Counters.Absent++
			case *it.Status == "half_day":
				out.Counters.HalfDay++
			case *it.Status == "on_leave":
				out.Counters.OnLeave++
			case *it.Status == "official_duty":
				out.Counters.OfficialDuty++
			}
			out.Items = append(out.Items, it)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		fields := []string{"name", "roles", "status"}
		if r.Notes {
			fields = append(fields, "note")
		}
		return logRead(ctx, tx, a, date, fields)
	})
	return out, err
}

// Save marks staff for one day, all or nothing. Saving the same rows again changes nothing. Changing an existing mark
// needs r.Edit.
func (s Service) Save(ctx context.Context, a audit.Actor, date string, in []Row, r Rights) (Result, error) {
	date, err := parseDate(date)
	if err != nil {
		return Result{}, err
	}
	if len(in) == 0 || len(in) > MaxRows {
		return Result{}, crud.FieldErrors{{Field: "rows", Code: "invalid_count", Message: fmt.Sprintf("Send between 1 and %d rows.", MaxRows)}}
	}
	var fe crud.FieldErrors
	seen := map[string]bool{}
	for i := range in {
		row := &in[i]
		row.UserID, row.Status, row.Note = strings.TrimSpace(row.UserID), strings.TrimSpace(row.Status), crud.TrimPtr(row.Note)
		key := "rows[" + row.UserID + "]."
		if seen[row.UserID] {
			fe.Add(key+"userId", "duplicate_user", "This person is listed twice.")
		}
		seen[row.UserID] = true
		if !validStatus(row.Status) {
			fe.Add(key+"status", "invalid_status", "Use one of: "+strings.Join(Statuses, ", ")+".")
		}
		fe.Optional(key+"note", "note", row.Note, 500)
	}
	if err := fe.OrNil(); err != nil {
		return Result{}, err
	}
	var out Result
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		ids := make([]string, len(in))
		for i, row := range in {
			ids[i] = row.UserID
		}
		staff := map[string]bool{}
		srows, err := tx.Query(ctx, staffCTE+` SELECT s.id::text FROM staff s WHERE s.id::text = ANY($3)`, "", "", ids)
		if err != nil {
			return err
		}
		for srows.Next() {
			var id string
			if err := srows.Scan(&id); err != nil {
				return err
			}
			staff[id] = true
		}
		srows.Close()
		if err := srows.Err(); err != nil {
			return err
		}
		var fe crud.FieldErrors
		for _, row := range in {
			if !staff[row.UserID] {
				fe.Add("rows["+row.UserID+"].userId", "not_staff", "This person is not an active staff member of the school.")
			}
		}
		if err := fe.OrNil(); err != nil {
			return err
		}
		// take turns when two people save the same day
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tn.ID+"|staff-attendance|"+date); err != nil {
			return err
		}
		type before struct {
			id     string
			status string
			note   *string
		}
		old := map[string]before{}
		orows, err := tx.Query(ctx, `SELECT user_id::text, id::text, status, note FROM staff_attendance_entries WHERE attendance_date = $1::date AND user_id::text = ANY($2)`, date, ids)
		if err != nil {
			return err
		}
		for orows.Next() {
			var uid string
			var b before
			if err := orows.Scan(&uid, &b.id, &b.status, &b.note); err != nil {
				return err
			}
			old[uid] = b
		}
		orows.Close()
		if err := orows.Err(); err != nil {
			return err
		}
		type change struct {
			row   Row
			prev  *before
			rowID string
		}
		var changes []change
		for _, row := range in {
			b, exists := old[row.UserID]
			if exists && b.status == row.Status && equalPtr(b.note, row.Note) {
				out.Unchanged++
				continue
			}
			if exists {
				if !r.Edit {
					return ErrEditRequired
				}
				bb := b
				changes = append(changes, change{row: row, prev: &bb})
				out.Updated++
			} else {
				changes = append(changes, change{row: row})
				out.Created++
			}
		}
		for _, c := range changes {
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO staff_attendance_entries (tenant_id, user_id, attendance_date, status, note, marked_by)
				VALUES ($1, $2::uuid, $3::date, $4, $5, $6::uuid)
				ON CONFLICT (tenant_id, user_id, attendance_date) DO UPDATE SET status = EXCLUDED.status, note = EXCLUDED.note, marked_by = EXCLUDED.marked_by
				RETURNING id::text`, tn.ID, c.row.UserID, date, c.row.Status, c.row.Note, a.UserID).Scan(&id); err != nil {
				return err
			}
			e := audit.Entry{Action: "staff_attendance.mark", ResourceType: "staff_attendance", ResourceID: id,
				After: map[string]any{"userId": c.row.UserID, "date": date, "status": c.row.Status, "hasNote": c.row.Note != nil}}
			if c.prev != nil {
				e.Action = "staff_attendance.change"
				e.Before = map[string]any{"userId": c.row.UserID, "date": date, "status": c.prev.status, "hasNote": c.prev.note != nil}
			}
			if err := audit.Record(ctx, tx, a, e); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func equalPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// GetSummary counts each staff member's marks over a month (YYYY-MM).
func (s Service) GetSummary(ctx context.Context, a audit.Actor, month string, f Filter) (Summary, error) {
	month = strings.TrimSpace(month)
	first, err := time.Parse("2006-01", month)
	if err != nil {
		return Summary{}, crud.FieldErrors{{Field: "month", Code: "invalid_month", Message: "Enter the month as YYYY-MM."}}
	}
	if f, err = cleanFilter(f); err != nil {
		return Summary{}, err
	}
	next := first.AddDate(0, 1, 0)
	out := Summary{Month: month, Items: []SummaryItem{}}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, staffCTE+`
			SELECT s.id::text, s.display_name, s.username, s.roles,
				count(e.id), count(*) FILTER (WHERE e.status = 'present'), count(*) FILTER (WHERE e.status = 'late'),
				count(*) FILTER (WHERE e.status = 'absent'), count(*) FILTER (WHERE e.status = 'half_day'),
				count(*) FILTER (WHERE e.status = 'on_leave'), count(*) FILTER (WHERE e.status = 'official_duty')
			FROM staff s
			LEFT JOIN staff_attendance_entries e ON e.user_id = s.id AND e.attendance_date >= $3::date AND e.attendance_date < $4::date
			GROUP BY s.id, s.display_name, s.username, s.roles
			ORDER BY lower(s.display_name), s.id`, f.RoleID, f.Q, first.Format("2006-01-02"), next.Format("2006-01-02"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it SummaryItem
			if err := rows.Scan(&it.UserID, &it.Name, &it.Username, &it.Roles, &it.Marked, &it.Present, &it.Late, &it.Absent, &it.HalfDay, &it.OnLeave, &it.OfficialDuty); err != nil {
				return err
			}
			out.Items = append(out.Items, it)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return logRead(ctx, tx, a, month, []string{"name", "roles", "status_counts"})
	})
	return out, err
}
