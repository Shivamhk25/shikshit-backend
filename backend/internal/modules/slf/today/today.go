// Package today implements SLF-02, the Today view a parent (or a student) opens first: the child, today's
// attendance, what is owed, unread notices and the next holidays and events.
//
// Rules enforced here (each has a test):
//   - the child rule is selfservice's (stuscope.SelfOrChildOfAccount) and is checked, with an audited read, on every
//     request, also when the cards come from the cache, so a link marked "no access" hides the child at once;
//   - a card the caller may not see (Cards) or whose module is off is nil, never an error;
//   - the cards are kept for 60 seconds per (institute, account, student, India date, cards allowed).
package today

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feedeclarations"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Card sizes and the cache lifetime.
const (
	EventDays  = 14
	MaxEvents  = 5
	MaxNotices = 3
	CacheTTL   = 60 * time.Second
)

// DuesReader is what the fees card needs (feedeclarations.Service, behind /me/fee-dues).
type DuesReader interface {
	MyDues(ctx context.Context, userID, studentID string) ([]feedeclarations.DueSchedule, error)
}

// NoticeReader is what the notices card needs (notify.Service, behind /me/notifications).
type NoticeReader interface {
	List(ctx context.Context, userID string, page, size int, unreadOnly bool) (notify.Inbox, error)
}

// Cards says which cards the caller may see; the API sets them from the caller's permissions.
type Cards struct{ Attendance, Fees, Notices, Events bool }

// Attendance is today's mark. Status is present, absent, late, holiday or not_marked; Tone is success, danger,
// warning or neutral.
type Attendance struct {
	Status, Label, Tone string
	Note                *string
}

// Due is the next schedule with something owed.
type Due struct {
	ScheduleName, DueOn string
	Amount              int
}

// Fees is what is owed: the total past its due date, and the next due.
type Fees struct {
	OverdueTotal int
	NextDue      *Due
}

// Notices are the account's in-app notifications.
type Notices struct {
	Unread int
	Latest []notify.Item
}

// View is the whole Today view; a nil card is one the caller may not see or whose module is off.
type View struct {
	Date       string
	Student    selfservice.Student
	Attendance *Attendance
	Fees       *Fees
	Notices    *Notices
	Events     *[]selfservice.Event
}

// Service builds Today views. Use New; the zero value has no cache.
type Service struct {
	Self    selfservice.Service
	Dues    DuesReader   // nil: no fees card
	Notices NoticeReader // nil: no notices card
	Now     func() time.Time

	mu      sync.Mutex
	entries map[string]entry
}

type entry struct {
	view  View
	until time.Time
}

// New returns a Service with its cache.
func New(self selfservice.Service, dues DuesReader, notices NoticeReader) *Service {
	return &Service{Self: self, Dues: dues, Notices: notices, entries: map[string]entry{}}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Get returns the Today view of one of the account's children (or the student themself). Any other student is
// selfservice.ErrNotFound.
func (s *Service) Get(ctx context.Context, a audit.Actor, userID, studentID string, cards Cards) (View, error) {
	st, err := s.Self.TodayStudent(ctx, a, userID, studentID)
	if err != nil {
		return View{}, err
	}
	t, _ := tenancy.FromContext(ctx)
	now := s.now()
	date := feecollection.Today(now)
	key := strings.Join([]string{t.ID, userID, st.ID, date, flags(cards)}, "|")
	if v, ok := s.cached(key, now); ok {
		v.Student = st
		return v, nil
	}
	v, err := s.build(ctx, a, userID, st, date, cards)
	if err != nil {
		return View{}, err
	}
	s.store(key, v, now)
	return v, nil
}

func flags(c Cards) string {
	b := []byte("----")
	for i, on := range []bool{c.Attendance, c.Fees, c.Notices, c.Events} {
		if on {
			b[i] = '1'
		}
	}
	return string(b)
}

func (s *Service) cached(key string, now time.Time) (View, bool) {
	if s.entries == nil {
		return View{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok || !now.Before(e.until) {
		return View{}, false
	}
	return e.view, true
}

func (s *Service) store(key string, v View, now time.Time) {
	if s.entries == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= 1024 {
		for k, e := range s.entries {
			if !now.Before(e.until) {
				delete(s.entries, k)
			}
		}
	}
	s.entries[key] = entry{view: v, until: now.Add(CacheTTL)}
}

func (s *Service) build(ctx context.Context, a audit.Actor, userID string, st selfservice.Student, date string, cards Cards) (View, error) {
	v := View{Date: date, Student: st}
	day, _ := time.Parse("2006-01-02", date)
	var holiday *string
	if cards.Events || cards.Attendance {
		events, err := s.Self.UpcomingEvents(ctx, day, EventDays, MaxEvents)
		switch {
		case errors.Is(err, selfservice.ErrModuleOff):
		case err != nil:
			return v, err
		default:
			for _, e := range events {
				if e.Kind == "holiday" && e.Date.Equal(day) && holiday == nil {
					title := e.Title
					holiday = &title
				}
			}
			if cards.Events {
				v.Events = &events
			}
		}
	}
	if cards.Attendance {
		// the calendar's day logic (SLF-03): one mark per day, the latest-updated when two registers share it
		c, err := s.Self.AttendanceCalendar(ctx, a, userID, st.ID, date[:7])
		switch {
		case errors.Is(err, selfservice.ErrNotFound): // Attendance off
		case err != nil:
			return v, err
		default:
			v.Attendance = attendance(c, day, holiday)
		}
	}
	if cards.Fees && s.Dues != nil {
		list, err := s.Dues.MyDues(ctx, userID, st.ID)
		switch {
		case errors.Is(err, feedeclarations.ErrNotFound): // not a parent's child (a student account), or no fees
		case err != nil:
			return v, err
		default:
			v.Fees = fees(list, date)
		}
	}
	if cards.Notices && s.Notices != nil {
		in, err := s.Notices.List(ctx, userID, 1, MaxNotices, false)
		if err != nil {
			return v, err
		}
		v.Notices = &Notices{Unread: in.UnreadCount, Latest: in.Items}
	}
	return v, nil
}

// tones maps a mark's category to the Today status and tone; excused and half days keep their own label.
var tones = map[string][2]string{
	"present": {"present", "success"}, "late": {"late", "warning"}, "absent": {"absent", "danger"},
	"excused": {"absent", "neutral"}, "half_day": {"present", "warning"}, "holiday": {"holiday", "neutral"},
}

func attendance(c selfservice.Calendar, day time.Time, holiday *string) *Attendance {
	for _, d := range c.Days {
		if d.Date.Equal(day) {
			t, ok := tones[d.Category]
			if !ok {
				t = [2]string{"present", "neutral"}
			}
			return &Attendance{Status: t[0], Tone: t[1], Label: d.StatusName, Note: d.Note}
		}
	}
	if holiday != nil {
		return &Attendance{Status: "holiday", Tone: "neutral", Label: *holiday}
	}
	return &Attendance{Status: "not_marked", Tone: "neutral", Label: "Not marked yet"}
}

func fees(list []feedeclarations.DueSchedule, date string) *Fees {
	f := &Fees{}
	for _, d := range list {
		if d.TotalDue <= 0 {
			continue
		}
		if d.DueDate < date {
			f.OverdueTotal += d.TotalDue
		} else if f.NextDue == nil {
			f.NextDue = &Due{ScheduleName: d.ScheduleName, DueOn: d.DueDate, Amount: d.TotalDue}
		}
	}
	return f
}
