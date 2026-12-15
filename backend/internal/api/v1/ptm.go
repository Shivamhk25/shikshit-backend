package apiv1

// SLF-10 parent-teacher meeting booking, written by hand. Staff operations need cns.ptm_schedules.* held tenant-wide
// (scopedResources); a teacher reads their own schedule with cns.ptms.view; parents need slf.ptm_booking.*. Which
// child, slot or booking is decided by the service (stuscope.ChildOfAccount): any other answers 404.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/cns/ptm"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// PtmService is what the meeting operations need (ptm.Service satisfies it).
type PtmService interface {
	ListEvents(ctx context.Context) ([]ptm.Event, error)
	CreateEvent(ctx context.Context, a audit.Actor, userID string, in ptm.EventInput) (ptm.Event, error)
	CancelEvent(ctx context.Context, a audit.Actor, id string) (ptm.Event, error)
	Schedule(ctx context.Context, a audit.Actor, userID string) ([]ptm.ScheduleSlot, error)
	Slots(ctx context.Context, userID, studentID string) ([]ptm.Slot, error)
	Bookings(ctx context.Context, a audit.Actor, userID string) ([]ptm.Booking, error)
	Book(ctx context.Context, a audit.Actor, userID, slotID, studentID string) (ptm.Booking, bool, error)
	Cancel(ctx context.Context, a audit.Actor, userID, id string) (ptm.Booking, error)
}

// WithPtm enables the meeting operations. Without it they answer 501.
func WithPtm(s PtmService) Option { return func(h *Handler) { h.ptm = s } }

func init() {
	for op, perm := range map[string][2]string{
		"ListPtmEvents": {"cns.ptm_schedules.view", "cns"}, "CreatePtmEvent": {"cns.ptm_schedules.create", "cns"},
		"CancelPtmEvent": {"cns.ptm_schedules.edit", "cns"}, "GetMyPtmSchedule": {"cns.ptms.view", "cns"},
		"ListMyPtmSlots": {"slf.ptm_booking.view", "slf"}, "ListMyPtmBookings": {"slf.ptm_booking.view", "slf"},
		"CreateMyPtmBooking": {"slf.ptm_booking.create", "slf"}, "CancelMyPtmBooking": {"slf.ptm_booking.create", "slf"},
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm[0], perm[1]}
	}
	// meeting days are staff data; a class-section grant (the Teacher role holds cns.*.*) does not reach them
	scopedResources["cns.ptm_schedules"] = &scopePolicy{}
}

// ptmFail is the error answer shared by the meeting operations.
type ptmFail gen.Problem

func (f ptmFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f ptmFail) VisitListPtmEventsResponse(w http.ResponseWriter) error      { return f.write(w) }
func (f ptmFail) VisitCreatePtmEventResponse(w http.ResponseWriter) error     { return f.write(w) }
func (f ptmFail) VisitCancelPtmEventResponse(w http.ResponseWriter) error     { return f.write(w) }
func (f ptmFail) VisitGetMyPtmScheduleResponse(w http.ResponseWriter) error   { return f.write(w) }
func (f ptmFail) VisitListMyPtmSlotsResponse(w http.ResponseWriter) error     { return f.write(w) }
func (f ptmFail) VisitListMyPtmBookingsResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f ptmFail) VisitCreateMyPtmBookingResponse(w http.ResponseWriter) error { return f.write(w) }
func (f ptmFail) VisitCancelMyPtmBookingResponse(w http.ResponseWriter) error { return f.write(w) }

// failPtm turns a service error into its problem answer; unknown errors come back as ok=false.
func failPtm(err error) (ptmFail, bool) {
	var fe crud.FieldErrors
	var ce ptm.ConflictError
	var fo ptm.ForbiddenError
	switch {
	case err == nil:
		return ptmFail{}, false
	case errors.Is(err, ptm.ErrNotFound):
		return ptmFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return ptmFail(validationProblem(fe)), true
	case errors.As(err, &ce):
		return ptmFail(problemBody(http.StatusConflict, ce.Code, ce.Message)), true
	case errors.As(err, &fo):
		return ptmFail(problemBody(http.StatusForbidden, "permission_denied", fo.Message)), true
	}
	return ptmFail{}, false
}

func (h *Handler) ptmUser(ctx context.Context) (string, *ptmFail, error) {
	if h.ptm == nil {
		return "", nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		f := ptmFail(slfUnauthenticated())
		return "", &f, nil
	}
	return uid, nil, nil
}

func toGenPtmEvent(x ptm.Event) gen.PtmEvent {
	return gen.PtmEvent{Id: mustUUID(x.ID), Title: x.Title, Venue: x.Venue, Mode: gen.PtmEventMode(x.Mode), SlotMinutes: x.SlotMinutes,
		CancelCutoffHours: x.CutoffHours, Status: gen.PtmEventStatus(x.Status), SlotCount: x.SlotCount, BookedCount: x.BookedCount, CreatedAt: x.CreatedAt}
}

func toGenPtmBooking(x ptm.Booking) gen.PtmBooking {
	return gen.PtmBooking{Id: mustUUID(x.ID), StudentId: mustUUID(x.StudentID), StudentName: x.StudentName, TeacherName: x.TeacherName,
		EventTitle: x.EventTitle, Venue: x.Venue, Mode: gen.PtmBookingMode(x.Mode), StartsAt: x.StartsAt, EndsAt: x.EndsAt,
		Status: gen.PtmBookingStatus(x.Status), CancelUntil: x.CancelUntil}
}

// ListPtmEvents implements GET /ptm-events.
func (h *Handler) ListPtmEvents(ctx context.Context, _ gen.ListPtmEventsRequestObject) (gen.ListPtmEventsResponseObject, error) {
	if h.ptm == nil {
		return nil, errNotConfigured
	}
	list, err := h.ptm.ListEvents(ctx)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	out := gen.PtmEventList{Items: make([]gen.PtmEvent, len(list))}
	for i, x := range list {
		out.Items[i] = toGenPtmEvent(x)
	}
	return gen.ListPtmEvents200JSONResponse(out), nil
}

// CreatePtmEvent implements POST /ptm-events.
func (h *Handler) CreatePtmEvent(ctx context.Context, req gen.CreatePtmEventRequestObject) (gen.CreatePtmEventResponseObject, error) {
	uid, f, err := h.ptmUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	if req.Body == nil {
		return ptmFail(validationProblem(crud.FieldErrors{{Field: "body", Code: "required", Message: "Send the meeting day."}})), nil
	}
	in := ptm.EventInput{Title: req.Body.Title, Mode: string(req.Body.Mode), Venue: req.Body.Venue, SlotMinutes: req.Body.SlotMinutes, CutoffHours: req.Body.CancelCutoffHours}
	for _, s := range req.Body.Slots {
		in.Slots = append(in.Slots, ptm.SlotInput{TeacherID: s.TeacherId.String(), StartsAt: s.StartsAt})
	}
	x, err := h.ptm.CreateEvent(ctx, actorFrom(ctx), uid, in)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	return gen.CreatePtmEvent201JSONResponse(toGenPtmEvent(x)), nil
}

// CancelPtmEvent implements POST /ptm-events/{id}/cancel.
func (h *Handler) CancelPtmEvent(ctx context.Context, req gen.CancelPtmEventRequestObject) (gen.CancelPtmEventResponseObject, error) {
	if h.ptm == nil {
		return nil, errNotConfigured
	}
	x, err := h.ptm.CancelEvent(ctx, actorFrom(ctx), req.Id)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	return gen.CancelPtmEvent200JSONResponse(toGenPtmEvent(x)), nil
}

// GetMyPtmSchedule implements GET /me/ptm-schedule.
func (h *Handler) GetMyPtmSchedule(ctx context.Context, _ gen.GetMyPtmScheduleRequestObject) (gen.GetMyPtmScheduleResponseObject, error) {
	uid, f, err := h.ptmUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	list, err := h.ptm.Schedule(ctx, actorFrom(ctx), uid)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	out := gen.PtmScheduleList{Items: make([]gen.PtmScheduleSlot, len(list))}
	for i, x := range list {
		out.Items[i] = gen.PtmScheduleSlot{SlotId: mustUUID(x.ID), EventTitle: x.EventTitle, Venue: x.Venue, Mode: gen.PtmScheduleSlotMode(x.Mode),
			StartsAt: x.StartsAt, EndsAt: x.EndsAt, StudentName: x.StudentName}
	}
	return gen.GetMyPtmSchedule200JSONResponse(out), nil
}

// ListMyPtmSlots implements GET /me/ptm-slots.
func (h *Handler) ListMyPtmSlots(ctx context.Context, req gen.ListMyPtmSlotsRequestObject) (gen.ListMyPtmSlotsResponseObject, error) {
	uid, f, err := h.ptmUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	list, err := h.ptm.Slots(ctx, uid, req.Params.StudentId)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	out := gen.PtmSlotList{Items: make([]gen.PtmSlot, len(list))}
	for i, x := range list {
		out.Items[i] = gen.PtmSlot{Id: mustUUID(x.ID), EventTitle: x.EventTitle, TeacherName: x.TeacherName, Venue: x.Venue,
			Mode: gen.PtmSlotMode(x.Mode), StartsAt: x.StartsAt, EndsAt: x.EndsAt}
	}
	return gen.ListMyPtmSlots200JSONResponse(out), nil
}

// ListMyPtmBookings implements GET /me/ptm-bookings.
func (h *Handler) ListMyPtmBookings(ctx context.Context, _ gen.ListMyPtmBookingsRequestObject) (gen.ListMyPtmBookingsResponseObject, error) {
	uid, f, err := h.ptmUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	list, err := h.ptm.Bookings(ctx, actorFrom(ctx), uid)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	out := gen.PtmBookingList{Items: make([]gen.PtmBooking, len(list))}
	for i, x := range list {
		out.Items[i] = toGenPtmBooking(x)
	}
	return gen.ListMyPtmBookings200JSONResponse(out), nil
}

// CreateMyPtmBooking implements POST /me/ptm-bookings.
func (h *Handler) CreateMyPtmBooking(ctx context.Context, req gen.CreateMyPtmBookingRequestObject) (gen.CreateMyPtmBookingResponseObject, error) {
	uid, f, err := h.ptmUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	if req.Body == nil {
		return ptmFail(validationProblem(crud.FieldErrors{{Field: "body", Code: "required", Message: "Send the booking."}})), nil
	}
	x, created, err := h.ptm.Book(ctx, actorFrom(ctx), uid, req.Body.SlotId.String(), req.Body.StudentId.String())
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	if !created {
		return gen.CreateMyPtmBooking200JSONResponse(toGenPtmBooking(x)), nil
	}
	return gen.CreateMyPtmBooking201JSONResponse(toGenPtmBooking(x)), nil
}

// CancelMyPtmBooking implements POST /me/ptm-bookings/{id}/cancel.
func (h *Handler) CancelMyPtmBooking(ctx context.Context, req gen.CancelMyPtmBookingRequestObject) (gen.CancelMyPtmBookingResponseObject, error) {
	uid, f, err := h.ptmUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	x, err := h.ptm.Cancel(ctx, actorFrom(ctx), uid, req.Id)
	if f, ok := failPtm(err); ok {
		return f, nil
	} else if err != nil {
		return nil, err
	}
	return gen.CancelMyPtmBooking200JSONResponse(toGenPtmBooking(x)), nil
}
