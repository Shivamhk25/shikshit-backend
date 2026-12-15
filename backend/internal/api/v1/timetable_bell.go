package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/timetable"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// TimetableBellScheduleService is what the bell schedule operations need (timetable.Service satisfies it).
type TimetableBellScheduleService interface {
	List(ctx context.Context, q crud.ListQuery, f timetable.Filter) (crud.Page[timetable.Schedule], error)
	Get(ctx context.Context, id string) (timetable.Schedule, error)
	Create(ctx context.Context, a audit.Actor, in timetable.Input) (timetable.Schedule, error)
	Update(ctx context.Context, a audit.Actor, id string, in timetable.Input) (timetable.Schedule, error)
	Delete(ctx context.Context, a audit.Actor, id string) error
}

// WithTimetableBellSchedules enables the /timetable-bell-schedules operations.
func WithTimetableBellSchedules(s TimetableBellScheduleService) Option {
	return func(h *Handler) { h.timetableBells = s }
}

func init() {
	for op, perm := range map[string]string{
		"ListTimetableBellSchedules": "view", "GetTimetableBellSchedule": "view", "CreateTimetableBellSchedule": "create",
		"UpdateTimetableBellSchedule": "edit", "DeleteTimetableBellSchedule": "delete",
	} {
		operationAccess[op] = struct{ Permission, Module string }{"aca.timetable_planner." + perm, "aca"}
	}
}

// bellFail renders a problem for any bell schedule operation.
type bellFail gen.Problem

func (f bellFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f bellFail) VisitListTimetableBellSchedulesResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f bellFail) VisitGetTimetableBellScheduleResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f bellFail) VisitCreateTimetableBellScheduleResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f bellFail) VisitUpdateTimetableBellScheduleResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f bellFail) VisitDeleteTimetableBellScheduleResponse(w http.ResponseWriter) error {
	return f.write(w)
}

func failBell(err error) (bellFail, bool) {
	var fe crud.FieldErrors
	var conflict resource.ConflictError
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return bellFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return bellFail(validationProblem(fe)), true
	case errors.As(err, &conflict):
		return bellFail(problemBody(http.StatusConflict, conflict.Code, conflict.Message)), true
	}
	return bellFail{}, false
}

func toGenBellSchedule(s timetable.Schedule) gen.TimetableBellSchedule {
	out := gen.TimetableBellSchedule{
		Id: mustUUID(s.ID), DivisionId: uuidPtr(s.DivisionID), DivisionName: s.DivisionName, Name: s.Name, Weekdays: s.Weekdays,
		EffectiveFrom: apiDate(s.EffectiveFrom), EffectiveTo: apiDatePtr(s.EffectiveTo), Status: gen.TimetableBellScheduleStatus(s.Status),
		Slots: make([]gen.TimetableBellSlot, len(s.Slots)), CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
	for i, sl := range s.Slots {
		out.Slots[i] = gen.TimetableBellSlot{Position: sl.Position, Kind: gen.TimetableBellSlotKind(sl.Kind), PeriodNo: sl.PeriodNo, Label: sl.Label, StartTime: sl.StartTime, EndTime: sl.EndTime}
	}
	return out
}

func bellInput(b gen.TimetableBellScheduleInput) timetable.Input {
	in := timetable.Input{DivisionID: nil, Name: b.Name, Weekdays: b.Weekdays, EffectiveFrom: domainDate(b.EffectiveFrom), EffectiveTo: domainDatePtr(b.EffectiveTo)}
	if b.DivisionId != nil {
		d := b.DivisionId.String()
		in.DivisionID = &d
	}
	if b.Status != nil {
		in.Status = string(*b.Status)
	}
	in.Slots = make([]timetable.Slot, len(b.Slots))
	for i, sl := range b.Slots {
		in.Slots[i] = timetable.Slot{Kind: string(sl.Kind), PeriodNo: sl.PeriodNo, Label: sl.Label, StartTime: sl.StartTime, EndTime: sl.EndTime}
	}
	return in
}

var errBellBody = bellFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required."))

// ListTimetableBellSchedules implements GET /timetable-bell-schedules.
func (h *Handler) ListTimetableBellSchedules(ctx context.Context, req gen.ListTimetableBellSchedulesRequestObject) (gen.ListTimetableBellSchedulesResponseObject, error) {
	if h.timetableBells == nil {
		return nil, errNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, nil, nil, crud.Sorts{"name": "s.name"}, "name") // order is fixed in the service
	if qerr != nil {
		return bellFail(validationProblem(qerr)), nil
	}
	f := timetable.Filter{DivisionID: str(req.Params.DivisionId), Status: str(req.Params.Status)}
	if f.DivisionID != "" && f.DivisionID != "default" && !refs.IsUUID(f.DivisionID) {
		return bellFail(validationProblem(crud.FieldErrors{{Field: "divisionId", Code: "invalid", Message: "Use a division id or default."}})), nil
	}
	p, err := h.timetableBells.List(ctx, q, f)
	if err != nil {
		return nil, err
	}
	out := gen.TimetableBellSchedulePage{Items: make([]gen.TimetableBellSchedule, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenBellSchedule(it)
	}
	return gen.ListTimetableBellSchedules200JSONResponse(out), nil
}

// GetTimetableBellSchedule implements GET /timetable-bell-schedules/{scheduleId}.
func (h *Handler) GetTimetableBellSchedule(ctx context.Context, req gen.GetTimetableBellScheduleRequestObject) (gen.GetTimetableBellScheduleResponseObject, error) {
	if h.timetableBells == nil {
		return nil, errNotConfigured
	}
	it, err := h.timetableBells.Get(ctx, req.ScheduleId.String())
	if f, ok := failBell(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetTimetableBellSchedule200JSONResponse(toGenBellSchedule(it)), nil
}

// CreateTimetableBellSchedule implements POST /timetable-bell-schedules.
func (h *Handler) CreateTimetableBellSchedule(ctx context.Context, req gen.CreateTimetableBellScheduleRequestObject) (gen.CreateTimetableBellScheduleResponseObject, error) {
	if h.timetableBells == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return errBellBody, nil
	}
	it, err := h.timetableBells.Create(ctx, actorFrom(ctx), bellInput(*req.Body))
	if f, ok := failBell(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateTimetableBellSchedule201JSONResponse(toGenBellSchedule(it)), nil
}

// UpdateTimetableBellSchedule implements PUT /timetable-bell-schedules/{scheduleId}.
func (h *Handler) UpdateTimetableBellSchedule(ctx context.Context, req gen.UpdateTimetableBellScheduleRequestObject) (gen.UpdateTimetableBellScheduleResponseObject, error) {
	if h.timetableBells == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return errBellBody, nil
	}
	it, err := h.timetableBells.Update(ctx, actorFrom(ctx), req.ScheduleId.String(), bellInput(*req.Body))
	if f, ok := failBell(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.UpdateTimetableBellSchedule200JSONResponse(toGenBellSchedule(it)), nil
}

// DeleteTimetableBellSchedule implements DELETE /timetable-bell-schedules/{scheduleId}.
func (h *Handler) DeleteTimetableBellSchedule(ctx context.Context, req gen.DeleteTimetableBellScheduleRequestObject) (gen.DeleteTimetableBellScheduleResponseObject, error) {
	if h.timetableBells == nil {
		return nil, errNotConfigured
	}
	err := h.timetableBells.Delete(ctx, actorFrom(ctx), req.ScheduleId.String())
	if f, ok := failBell(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.DeleteTimetableBellSchedule204Response{}, nil
}
