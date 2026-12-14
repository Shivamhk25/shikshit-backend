package apiv1

// ATT-05 Staff attendance: written by hand. HR data, so a grant limited to class sections never reaches it
// (scopedResources), a read-only support visit cannot open it (documentOperations), and the services log every read
// to data_access_log. The note text needs att.staff_attendance_notes.view on top of the operation's permission.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/att/staffattendance"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

const staffNotesPermission = "att.staff_attendance_notes.view"

// StaffAttendanceService is what the staff attendance operations need (staffattendance.Service satisfies it).
type StaffAttendanceService interface {
	GetDay(ctx context.Context, a audit.Actor, date string, f staffattendance.Filter, r staffattendance.Rights) (staffattendance.Day, error)
	Save(ctx context.Context, a audit.Actor, date string, rows []staffattendance.Row, r staffattendance.Rights) (staffattendance.Result, error)
	GetSummary(ctx context.Context, a audit.Actor, month string, f staffattendance.Filter) (staffattendance.Summary, error)
}

// WithStaffAttendance enables the /staff-attendances operations.
func WithStaffAttendance(s StaffAttendanceService) Option {
	return func(h *Handler) { h.staffAttendance = s }
}

func init() {
	for op, perm := range map[string]string{
		"GetStaffAttendanceDay": "att.staff_attendance.view", "SaveStaffAttendanceDay": "att.staff_attendance.create",
		"GetStaffAttendanceSummary": "att.staff_attendance.view",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "att"}
		documentOperations[op] = true
	}
}

type staffAttendanceFail gen.Problem

func (f staffAttendanceFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f staffAttendanceFail) VisitGetStaffAttendanceDayResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f staffAttendanceFail) VisitSaveStaffAttendanceDayResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f staffAttendanceFail) VisitGetStaffAttendanceSummaryResponse(w http.ResponseWriter) error {
	return f.write(w)
}

func failStaffAttendance(err error) (staffAttendanceFail, bool) {
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return staffAttendanceFail(validationProblem(fe)), true
	case errors.Is(err, staffattendance.ErrEditRequired):
		return staffAttendanceFail(problemBody(http.StatusForbidden, "edit_required", "Changing a mark that is already saved needs permission to edit staff attendance.")), true
	}
	return staffAttendanceFail{}, false
}

func staffAttendanceRights(ctx context.Context) staffattendance.Rights {
	a, ok := AccessFrom(ctx)
	if !ok {
		return staffattendance.Rights{}
	}
	return staffattendance.Rights{Edit: a.Effective.Can("att.staff_attendance.edit"), Notes: a.Effective.Can(staffNotesPermission)}
}

// GetStaffAttendanceDay implements GET /staff-attendances/day.
func (h *Handler) GetStaffAttendanceDay(ctx context.Context, req gen.GetStaffAttendanceDayRequestObject) (gen.GetStaffAttendanceDayResponseObject, error) {
	if h.staffAttendance == nil {
		return nil, errNotConfigured
	}
	f := staffattendance.Filter{}
	if req.Params.RoleId != nil {
		f.RoleID = req.Params.RoleId.String()
	}
	if req.Params.Q != nil {
		f.Q = *req.Params.Q
	}
	d, err := h.staffAttendance.GetDay(ctx, actorFrom(ctx), req.Params.Date.Format("2006-01-02"), f, staffAttendanceRights(ctx))
	if fl, ok := failStaffAttendance(err); ok {
		return fl, nil
	}
	if err != nil {
		return nil, err
	}
	c := d.Counters
	out := gen.StaffAttendanceDay{Date: apiDate(d.Date), NotesVisible: d.NotesVisible, Items: make([]gen.StaffAttendanceItem, len(d.Items)),
		Counters: gen.StaffAttendanceCounters{Everybody: c.Everybody, NotMarked: c.NotMarked, Present: c.Present, Late: c.Late, Absent: c.Absent,
			HalfDay: c.HalfDay, OnLeave: c.OnLeave, OfficialDuty: c.OfficialDuty}}
	for i, it := range d.Items {
		gi := gen.StaffAttendanceItem{UserId: mustUUID(it.UserID), Name: it.Name, Username: it.Username, Roles: it.Roles, Note: it.Note, MarkedBy: it.MarkedBy, MarkedAt: it.MarkedAt}
		if it.Status != nil {
			st := gen.StaffAttendanceItemStatus(*it.Status)
			gi.Status = &st
		}
		out.Items[i] = gi
	}
	return gen.GetStaffAttendanceDay200JSONResponse(out), nil
}

// SaveStaffAttendanceDay implements PUT /staff-attendances/day.
func (h *Handler) SaveStaffAttendanceDay(ctx context.Context, req gen.SaveStaffAttendanceDayRequestObject) (gen.SaveStaffAttendanceDayResponseObject, error) {
	if h.staffAttendance == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return staffAttendanceFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	rows := make([]staffattendance.Row, len(req.Body.Rows))
	for i, r := range req.Body.Rows {
		rows[i] = staffattendance.Row{UserID: r.UserId.String(), Status: string(r.Status), Note: r.Note}
	}
	res, err := h.staffAttendance.Save(ctx, actorFrom(ctx), req.Body.Date.Format("2006-01-02"), rows, staffAttendanceRights(ctx))
	if fl, ok := failStaffAttendance(err); ok {
		return fl, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SaveStaffAttendanceDay200JSONResponse(gen.StaffAttendanceResult{Created: res.Created, Updated: res.Updated, Unchanged: res.Unchanged}), nil
}

// GetStaffAttendanceSummary implements GET /staff-attendances/summary.
func (h *Handler) GetStaffAttendanceSummary(ctx context.Context, req gen.GetStaffAttendanceSummaryRequestObject) (gen.GetStaffAttendanceSummaryResponseObject, error) {
	if h.staffAttendance == nil {
		return nil, errNotConfigured
	}
	f := staffattendance.Filter{}
	if req.Params.RoleId != nil {
		f.RoleID = req.Params.RoleId.String()
	}
	if req.Params.Q != nil {
		f.Q = *req.Params.Q
	}
	sum, err := h.staffAttendance.GetSummary(ctx, actorFrom(ctx), req.Params.Month, f)
	if fl, ok := failStaffAttendance(err); ok {
		return fl, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.StaffAttendanceSummary{Month: sum.Month, Items: make([]gen.StaffAttendanceSummaryItem, len(sum.Items))}
	for i, it := range sum.Items {
		out.Items[i] = gen.StaffAttendanceSummaryItem{UserId: mustUUID(it.UserID), Name: it.Name, Username: it.Username, Roles: it.Roles, Marked: it.Marked,
			Present: it.Present, Late: it.Late, Absent: it.Absent, HalfDay: it.HalfDay, OnLeave: it.OnLeave, OfficialDuty: it.OfficialDuty}
	}
	return gen.GetStaffAttendanceSummary200JSONResponse(out), nil
}
