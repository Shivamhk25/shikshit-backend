// Package ptm implements SLF-10 parent-teacher meeting booking. Staff create a meeting day with time slots per
// teacher; a teacher reads their own schedule; a parent lists the free slots of their child's teachers and books or
// cancels one.
//
// Rules enforced here (each has a test):
//   - a parent acts only for a child stuscope.ChildOfAccount allows, while the Counseling and Students modules are
//     on; any other child, slot or booking answers ErrNotFound (never "forbidden", so ids cannot be probed);
//   - a slot is offered and bookable only for teachers assigned to the class section the child is enrolled in;
//   - capacity is one: the partial unique index ptm_bookings_one_per_slot decides, so concurrent bookers cannot both win;
//   - booking is idempotent for the same account, slot and child; a child has one live booking per teacher per day;
//   - only the account that booked may cancel, and not inside the day's cancellation cut-off (default 24 hours);
//   - other parents' bookings are never returned, and a teacher sees only the booked child's name;
//   - every mutation and every read of names is audited.
package ptm

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/stuscope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// DefaultCutoffHours is the cancellation cut-off when the meeting day sets none (open question Q1).
const DefaultCutoffHours = 24

// MaxSlots is the most slots one meeting day takes in one request.
const MaxSlots = 200

// ErrNotFound is returned for anything the caller may not see, a malformed id, or a module that is off.
var ErrNotFound = errors.New("ptm: not found")

// ConflictError refuses an action that clashes with the state of things (409 with Code).
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "ptm: " + e.Message }

// ForbiddenError refuses an action on something the caller can see but may not change (403).
type ForbiddenError struct{ Message string }

func (e ForbiddenError) Error() string { return "ptm: " + e.Message }

// Event is a meeting day.
type Event struct {
	ID, Title, Mode, Status  string
	Venue                    *string
	SlotMinutes, CutoffHours int
	SlotCount, BookedCount   int
	CreatedAt                time.Time
}

// SlotInput is one slot of a new day.
type SlotInput struct {
	TeacherID string
	StartsAt  time.Time
}

// EventInput creates a meeting day; CutoffHours nil means DefaultCutoffHours.
type EventInput struct {
	Title, Mode string
	Venue       *string
	SlotMinutes int
	CutoffHours *int
	Slots       []SlotInput
}

// ScheduleSlot is one slot of the signed-in teacher; StudentName is nil while the slot is free.
type ScheduleSlot struct {
	ID, EventTitle, Mode string
	Venue, StudentName   *string
	StartsAt, EndsAt     time.Time
}

// Slot is a free slot as a parent sees it.
type Slot struct {
	ID, EventTitle, TeacherName, Mode string
	Venue                             *string
	StartsAt, EndsAt                  time.Time
}

// Booking is a parent's booking.
type Booking struct {
	ID, StudentID, StudentName, TeacherName, EventTitle, Mode, Status string
	Venue                                                             *string
	StartsAt, EndsAt, CancelUntil                                     time.Time
}

// Service runs meeting booking in the caller's institute (row-level security).
type Service struct {
	DB tenancy.Beginner
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func parseID(v string) (string, bool) {
	u, err := uuid.Parse(strings.TrimSpace(v))
	if err != nil {
		return "", false
	}
	return u.String(), true
}

// modulesOn reports whether Counseling and Students are both on for the institute.
func modulesOn(ctx context.Context, tx pgx.Tx) (bool, error) {
	var on bool
	err := tx.QueryRow(ctx, `SELECT count(DISTINCT module_code) = 2 FROM tenant_modules WHERE enabled AND module_code IN ('cns', 'stu')`).Scan(&on)
	return on, err
}

// child reports whether the parent account may act for the student, while the modules are on.
func child(ctx context.Context, tx pgx.Tx, userID, studentID string) (bool, error) {
	on, err := modulesOn(ctx, tx)
	if err != nil || !on {
		return false, err
	}
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students s WHERE s.id = $2::uuid AND s.deleted_at IS NULL AND `+
		stuscope.ChildOfAccount("s.id", "$1")+`)`, userID, studentID).Scan(&ok)
	return ok, err
}

// teacherOfChild is true when the slot's teacher is assigned the class section the student is enrolled in.
func teacherOfChild(slotAlias, studentParam string) string {
	return `EXISTS (SELECT 1 FROM scope_assignments sa JOIN class_section_mappings csm ON csm.id::text = sa.scope_ref AND csm.tenant_id = sa.tenant_id AND csm.deleted_at IS NULL
		JOIN student_enrollments se ON se.tenant_id = csm.tenant_id AND se.year_id = csm.year_id AND se.class_id = csm.class_id AND se.section_id = csm.section_id AND se.deleted_at IS NULL AND se.status = 'enrolled'
		WHERE sa.user_id = ` + slotAlias + `.teacher_user_id AND sa.scope_type = 'class_section' AND sa.starts_at <= now() AND (sa.ends_at IS NULL OR sa.ends_at > now())
		AND se.student_id = ` + studentParam + `::uuid)`
}

// ---- staff and teacher

const eventCols = `e.id::text, e.title, e.venue, e.mode, e.slot_minutes, e.cancel_cutoff_hours, e.status, e.created_at,
	(SELECT count(*) FROM ptm_slots sl WHERE sl.tenant_id = e.tenant_id AND sl.event_id = e.id),
	(SELECT count(*) FROM ptm_bookings b WHERE b.tenant_id = e.tenant_id AND b.event_id = e.id AND b.status = 'booked')`

func scanEvent(r pgx.Row) (Event, error) {
	var x Event
	err := r.Scan(&x.ID, &x.Title, &x.Venue, &x.Mode, &x.SlotMinutes, &x.CutoffHours, &x.Status, &x.CreatedAt, &x.SlotCount, &x.BookedCount)
	return x, err
}

// ListEvents returns the meeting days, newest first.
func (s Service) ListEvents(ctx context.Context) ([]Event, error) {
	out := []Event{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+eventCols+` FROM ptm_events e WHERE e.deleted_at IS NULL ORDER BY e.created_at DESC, e.id LIMIT 200`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanEvent(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// Normalise validates a new meeting day against the clock.
func Normalise(in EventInput, now time.Time) (EventInput, error) {
	var fe crud.FieldErrors
	in.Title = strings.TrimSpace(in.Title)
	fe.Required("title", "title", in.Title, 120)
	if in.Mode != "in_person" && in.Mode != "online" {
		fe.Add("mode", "invalid", "Choose in person or online.")
	}
	if in.SlotMinutes < 5 || in.SlotMinutes > 120 {
		fe.Add("slotMinutes", "out_of_range", "A slot lasts 5 to 120 minutes.")
	}
	if in.CutoffHours != nil && (*in.CutoffHours < 0 || *in.CutoffHours > 168) {
		fe.Add("cancelCutoffHours", "out_of_range", "The cancellation cut-off is 0 to 168 hours.")
	}
	if len(in.Slots) < 1 || len(in.Slots) > MaxSlots {
		fe.Add("slots", "out_of_range", "Add 1 to 200 slots.")
	}
	byTeacher := map[string][]time.Time{}
	for _, sl := range in.Slots {
		id, ok := parseID(sl.TeacherID)
		if !ok {
			fe.Add("slots", "unknown_teacher", "A slot names a teacher that does not exist.")
			break
		}
		if !sl.StartsAt.After(now) {
			fe.Add("slots", "slot_past", "Every slot must start in the future.")
			break
		}
		byTeacher[id] = append(byTeacher[id], sl.StartsAt)
	}
	gap := time.Duration(in.SlotMinutes) * time.Minute
	for _, ts := range byTeacher {
		sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
		for i := 1; i < len(ts); i++ {
			if ts[i].Sub(ts[i-1]) < gap {
				fe.Add("slots", "slot_exists", "A teacher has two slots that overlap.")
				return in, fe.OrNil()
			}
		}
	}
	return in, fe.OrNil()
}

// CreateEvent stores a meeting day and its slots in one transaction.
func (s Service) CreateEvent(ctx context.Context, a audit.Actor, userID string, in EventInput) (Event, error) {
	in, err := Normalise(in, s.now())
	if err != nil {
		return Event{}, err
	}
	uid, ok := parseID(userID)
	if !ok {
		return Event{}, ErrNotFound
	}
	tn, ok := tenancy.FromContext(ctx)
	if !ok {
		return Event{}, tenancy.ErrNoTenant
	}
	cutoff := DefaultCutoffHours
	if in.CutoffHours != nil {
		cutoff = *in.CutoffHours
	}
	var out Event
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		teachers := map[string]bool{}
		for _, sl := range in.Slots {
			id, _ := parseID(sl.TeacherID)
			teachers[id] = true
		}
		ids := make([]string, 0, len(teachers))
		for id := range teachers {
			ids = append(ids, id)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE id = ANY($1::uuid[]) AND status = 'active' AND deleted_at IS NULL`, ids).Scan(&n); err != nil {
			return err
		}
		if n != len(ids) {
			var fe crud.FieldErrors
			fe.Add("slots", "unknown_teacher", "A slot names a teacher that is not an active user.")
			return fe
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO ptm_events (tenant_id, title, venue, mode, slot_minutes, cancel_cutoff_hours, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7::uuid) RETURNING id::text`, tn.ID, in.Title, in.Venue, in.Mode, in.SlotMinutes, cutoff, uid).Scan(&id); err != nil {
			return err
		}
		for _, sl := range in.Slots {
			end := sl.StartsAt.Add(time.Duration(in.SlotMinutes) * time.Minute)
			// refuse a slot that overlaps another slot of the same teacher, in any meeting day
			tag, err := tx.Exec(ctx, `INSERT INTO ptm_slots (tenant_id, event_id, teacher_user_id, starts_at, ends_at)
				SELECT $1, $2::uuid, $3::uuid, $4, $5 WHERE NOT EXISTS (SELECT 1 FROM ptm_slots o WHERE o.teacher_user_id = $3::uuid AND o.starts_at < $5 AND o.ends_at > $4)`,
				tn.ID, id, sl.TeacherID, sl.StartsAt, end)
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23505" || err == nil && tag.RowsAffected() == 0 {
				return ConflictError{"slot_exists", "A teacher already has a slot at that time."}
			}
			if err != nil {
				return err
			}
		}
		x, err := scanEvent(tx.QueryRow(ctx, `SELECT `+eventCols+` FROM ptm_events e WHERE e.id = $1::uuid`, id))
		if err != nil {
			return err
		}
		out = x
		return audit.Record(ctx, tx, a, audit.Entry{Action: "cns.ptm_schedules.create", ResourceType: "ptm_event", ResourceID: id,
			After: map[string]any{"title": in.Title, "mode": in.Mode, "slots": len(in.Slots), "cancelCutoffHours": cutoff}})
	})
	return out, err
}

// CancelEvent cancels a meeting day and every live booking in it. Cancelling a cancelled day returns it.
func (s Service) CancelEvent(ctx context.Context, a audit.Actor, id string) (Event, error) {
	eid, ok := parseID(id)
	if !ok {
		return Event{}, ErrNotFound
	}
	var out Event
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE ptm_events SET status = 'cancelled' WHERE id = $1::uuid AND deleted_at IS NULL AND status = 'open'`, eid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			b, err := tx.Exec(ctx, `UPDATE ptm_bookings SET status = 'cancelled', cancelled_at = $2, cancel_reason = 'event_cancelled' WHERE event_id = $1::uuid AND status = 'booked'`, eid, s.now())
			if err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, a, audit.Entry{Action: "cns.ptm_schedules.edit", ResourceType: "ptm_event", ResourceID: eid,
				After: map[string]any{"status": "cancelled", "bookingsCancelled": b.RowsAffected()}}); err != nil {
				return err
			}
		}
		x, err := scanEvent(tx.QueryRow(ctx, `SELECT `+eventCols+` FROM ptm_events e WHERE e.id = $1::uuid AND e.deleted_at IS NULL`, eid))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		out = x
		return err
	})
	return out, err
}

// Schedule returns the slots of the signed-in teacher in open meeting days, and records the read.
func (s Service) Schedule(ctx context.Context, a audit.Actor, userID string) ([]ScheduleSlot, error) {
	uid, ok := parseID(userID)
	if !ok {
		return nil, ErrNotFound
	}
	out := []ScheduleSlot{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT sl.id::text, e.title, e.venue, e.mode, sl.starts_at, sl.ends_at,
				CASE WHEN b.id IS NULL THEN NULL ELSE btrim(st.first_name || ' ' || COALESCE(st.last_name, '')) END
			FROM ptm_slots sl JOIN ptm_events e ON e.tenant_id = sl.tenant_id AND e.id = sl.event_id AND e.deleted_at IS NULL AND e.status = 'open'
			LEFT JOIN ptm_bookings b ON b.tenant_id = sl.tenant_id AND b.slot_id = sl.id AND b.status = 'booked'
			LEFT JOIN students st ON st.tenant_id = b.tenant_id AND st.id = b.student_id
			WHERE sl.teacher_user_id = $1::uuid ORDER BY sl.starts_at LIMIT 500`, uid)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x ScheduleSlot
			if err := rows.Scan(&x.ID, &x.EventTitle, &x.Venue, &x.Mode, &x.StartsAt, &x.EndsAt, &x.StudentName); err != nil {
				return err
			}
			out = append(out, x)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "cns.ptms.read", ResourceType: "ptm_slot", After: map[string]any{"count": len(out)}})
	})
	return out, err
}

// ---- parent

// Slots returns the free future slots of the teachers of one of the account's children.
func (s Service) Slots(ctx context.Context, userID, studentID string) ([]Slot, error) {
	uid, ok1 := parseID(userID)
	sid, ok2 := parseID(studentID)
	if !ok1 || !ok2 {
		return nil, ErrNotFound
	}
	out := []Slot{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if ok, err := child(ctx, tx, uid, sid); err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT sl.id::text, e.title, u.display_name, e.venue, e.mode, sl.starts_at, sl.ends_at
			FROM ptm_slots sl JOIN ptm_events e ON e.tenant_id = sl.tenant_id AND e.id = sl.event_id AND e.deleted_at IS NULL AND e.status = 'open'
			JOIN users u ON u.tenant_id = sl.tenant_id AND u.id = sl.teacher_user_id AND u.status = 'active' AND u.deleted_at IS NULL
			WHERE sl.starts_at > $2 AND `+teacherOfChild("sl", "$1")+`
			AND NOT EXISTS (SELECT 1 FROM ptm_bookings b WHERE b.tenant_id = sl.tenant_id AND b.slot_id = sl.id AND b.status = 'booked')
			ORDER BY sl.starts_at, sl.id LIMIT 200`, sid, s.now())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Slot
			if err := rows.Scan(&x.ID, &x.EventTitle, &x.TeacherName, &x.Venue, &x.Mode, &x.StartsAt, &x.EndsAt); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

const bookingCols = `b.id::text, b.student_id::text, btrim(st.first_name || ' ' || COALESCE(st.last_name, '')), u.display_name, e.title, e.venue, e.mode,
	sl.starts_at, sl.ends_at, b.status, sl.starts_at - e.cancel_cutoff_hours * interval '1 hour'`

const bookingFrom = `FROM ptm_bookings b
	JOIN ptm_slots sl ON sl.tenant_id = b.tenant_id AND sl.id = b.slot_id
	JOIN ptm_events e ON e.tenant_id = sl.tenant_id AND e.id = sl.event_id
	JOIN users u ON u.tenant_id = sl.tenant_id AND u.id = sl.teacher_user_id
	JOIN students st ON st.tenant_id = b.tenant_id AND st.id = b.student_id`

func scanBooking(r pgx.Row) (Booking, error) {
	var x Booking
	err := r.Scan(&x.ID, &x.StudentID, &x.StudentName, &x.TeacherName, &x.EventTitle, &x.Venue, &x.Mode, &x.StartsAt, &x.EndsAt, &x.Status, &x.CancelUntil)
	return x, err
}

func getBooking(ctx context.Context, tx pgx.Tx, id string) (Booking, error) {
	return scanBooking(tx.QueryRow(ctx, `SELECT `+bookingCols+` `+bookingFrom+` WHERE b.id = $1::uuid`, id))
}

// Bookings returns the bookings the account made for its linked children, newest first, and records the read.
func (s Service) Bookings(ctx context.Context, a audit.Actor, userID string) ([]Booking, error) {
	uid, ok := parseID(userID)
	if !ok {
		return nil, ErrNotFound
	}
	out := []Booking{}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if on, err := modulesOn(ctx, tx); err != nil || !on {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+bookingCols+` `+bookingFrom+` WHERE b.booked_by = $1::uuid AND `+stuscope.ChildOfAccount("b.student_id", "$1")+`
			ORDER BY b.created_at DESC, b.id LIMIT 100`, uid)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanBooking(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return audit.Record(ctx, tx, a, audit.Entry{Action: "slf.ptm_bookings.read", ResourceType: "ptm_booking", After: map[string]any{"count": len(out)}})
	})
	return out, err
}

// Book books a slot for one of the account's children. created is false when the same account had already booked
// the same slot for the same child (the existing booking is returned).
func (s Service) Book(ctx context.Context, a audit.Actor, userID, slotID, studentID string) (out Booking, created bool, err error) {
	uid, ok1 := parseID(userID)
	slid, ok2 := parseID(slotID)
	sid, ok3 := parseID(studentID)
	tn, ok4 := tenancy.FromContext(ctx)
	if !ok1 || !ok2 || !ok3 {
		return out, false, ErrNotFound
	}
	if !ok4 {
		return out, false, tenancy.ErrNoTenant
	}
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if ok, err := child(ctx, tx, uid, sid); err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		var eventID, teacherID, evStatus string
		var starts time.Time
		err := tx.QueryRow(ctx, `SELECT sl.event_id::text, sl.teacher_user_id::text, e.status, sl.starts_at
			FROM ptm_slots sl JOIN ptm_events e ON e.tenant_id = sl.tenant_id AND e.id = sl.event_id AND e.deleted_at IS NULL
			WHERE sl.id = $1::uuid AND `+teacherOfChild("sl", "$2"), slid, sid).Scan(&eventID, &teacherID, &evStatus, &starts)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if evStatus != "open" {
			return ConflictError{"event_cancelled", "This meeting day was cancelled."}
		}
		if !starts.After(s.now()) {
			return ConflictError{"slot_past", "This slot has already started."}
		}
		var id string
		err = tx.QueryRow(ctx, `INSERT INTO ptm_bookings (tenant_id, slot_id, event_id, teacher_user_id, student_id, booked_by)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid) ON CONFLICT DO NOTHING RETURNING id::text`,
			tn.ID, slid, eventID, teacherID, sid, uid).Scan(&id)
		switch {
		case err == nil:
			created = true
			if err := audit.Record(ctx, tx, a, audit.Entry{Action: "slf.ptm_booking.create", ResourceType: "ptm_booking", ResourceID: id,
				After: map[string]any{"slotId": slid, "studentId": sid}}); err != nil {
				return err
			}
		case errors.Is(err, pgx.ErrNoRows):
			// the slot or the child's place with this teacher is taken: same account and child again is a repeat
			err = tx.QueryRow(ctx, `SELECT id::text FROM ptm_bookings WHERE slot_id = $1::uuid AND status = 'booked' AND booked_by = $2::uuid AND student_id = $3::uuid`, slid, uid, sid).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				var mine bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ptm_bookings WHERE event_id = $1::uuid AND teacher_user_id = $2::uuid AND student_id = $3::uuid AND status = 'booked')`,
					eventID, teacherID, sid).Scan(&mine); err != nil {
					return err
				}
				if mine {
					return ConflictError{"already_booked", "This child already has a slot with this teacher."}
				}
				return ConflictError{"slot_taken", "This slot has just been booked by someone else."}
			}
			if err != nil {
				return err
			}
		default:
			return err
		}
		out, err = getBooking(ctx, tx, id)
		return err
	})
	return out, created && err == nil, err
}

// Cancel cancels a booking of the account. Cancelling a cancelled booking returns it.
func (s Service) Cancel(ctx context.Context, a audit.Actor, userID, id string) (Booking, error) {
	uid, ok1 := parseID(userID)
	bid, ok2 := parseID(id)
	if !ok1 || !ok2 {
		return Booking{}, ErrNotFound
	}
	var out Booking
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var sid, by, status string
		var cancelUntil time.Time
		err := tx.QueryRow(ctx, `SELECT b.student_id::text, b.booked_by::text, b.status, sl.starts_at - e.cancel_cutoff_hours * interval '1 hour'
			FROM ptm_bookings b JOIN ptm_slots sl ON sl.tenant_id = b.tenant_id AND sl.id = b.slot_id
			JOIN ptm_events e ON e.tenant_id = sl.tenant_id AND e.id = sl.event_id WHERE b.id = $1::uuid FOR UPDATE OF b`, bid).Scan(&sid, &by, &status, &cancelUntil)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ok, err := child(ctx, tx, uid, sid); err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		if by != uid {
			return ForbiddenError{"Only the person who booked this meeting can cancel it."}
		}
		if status == "booked" {
			if s.now().After(cancelUntil) {
				return ConflictError{"too_late", "This meeting can no longer be cancelled online; please contact the school."}
			}
			if _, err := tx.Exec(ctx, `UPDATE ptm_bookings SET status = 'cancelled', cancelled_at = $2, cancel_reason = 'parent' WHERE id = $1::uuid`, bid, s.now()); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, a, audit.Entry{Action: "slf.ptm_booking.cancel", ResourceType: "ptm_booking", ResourceID: bid,
				After: map[string]any{"studentId": sid}}); err != nil {
				return err
			}
		}
		out, err = getBooking(ctx, tx, bid)
		return err
	})
	return out, err
}
