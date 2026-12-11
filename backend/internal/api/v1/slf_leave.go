package apiv1

// SLF-08 leave and absence requests, written by hand. The middleware checks slf.leave_and.view / .create (403
// without it); which child is decided by the service (stuscope.SelfOrChildOfAccount), any other answers 404.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/leave"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// LeaveRequestService is what the leave request operations need (leave.Service satisfies it).
type LeaveRequestService interface {
	List(ctx context.Context, a audit.Actor, userID, studentID string) ([]leave.Request, error)
	Create(ctx context.Context, a audit.Actor, userID string, in leave.Input) (leave.Request, error)
	Withdraw(ctx context.Context, a audit.Actor, access authz.Access, userID, id string) (leave.Request, error)
}

// WithLeaveRequests enables /me/leave-requests. Without it the operations answer 501.
func WithLeaveRequests(s LeaveRequestService) Option { return func(h *Handler) { h.leaveRequests = s } }

func init() {
	for op, perm := range map[string]string{
		"ListMyLeaveRequests": "slf.leave_and.view", "CreateMyLeaveRequest": "slf.leave_and.create", "WithdrawMyLeaveRequest": "slf.leave_and.create",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "slf"}
	}
}

// leaveFail is the error answer shared by the leave operations.
type leaveFail gen.Problem

func (f leaveFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f leaveFail) VisitListMyLeaveRequestsResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f leaveFail) VisitCreateMyLeaveRequestResponse(w http.ResponseWriter) error { return f.write(w) }
func (f leaveFail) VisitWithdrawMyLeaveRequestResponse(w http.ResponseWriter) error {
	return f.write(w)
}

// failLeave turns a service error into its problem answer; unknown errors come back as ok=false.
func failLeave(err error) (leaveFail, bool) {
	var fe crud.FieldErrors
	var ce leave.ConflictError
	var fo leave.ForbiddenError
	var afo approvals.ForbiddenError
	switch {
	case errors.Is(err, leave.ErrNotFound), errors.Is(err, approvals.ErrNotFound):
		return leaveFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return leaveFail(validationProblem(fe)), true
	case errors.As(err, &ce):
		return leaveFail(problemBody(http.StatusConflict, ce.Code, ce.Message)), true
	case errors.As(err, &fo):
		return leaveFail(problemBody(http.StatusForbidden, "permission_denied", fo.Message)), true
	case errors.As(err, &afo):
		return leaveFail(problemBody(http.StatusForbidden, "permission_denied", afo.Message)), true
	}
	return leaveFail{}, false
}

func toGenLeave(x leave.Request) gen.LeaveRequest {
	return gen.LeaveRequest{Id: mustUUID(x.ID), Code: x.Code, StudentId: mustUUID(x.StudentID), StudentName: x.StudentName,
		FirstDayAway: apiDate(x.FirstDayAway), LastDayAway: apiDate(x.LastDayAway), Reason: x.Reason,
		Status: gen.LeaveRequestStatus(x.Status), DecisionNote: x.DecisionNote, RequestedAt: x.RequestedAt, DecidedAt: x.DecidedAt}
}

func (h *Handler) leaveUser(ctx context.Context) (string, *leaveFail, error) {
	if h.leaveRequests == nil {
		return "", nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		f := leaveFail(slfUnauthenticated())
		return "", &f, nil
	}
	return uid, nil, nil
}

// ListMyLeaveRequests implements GET /me/leave-requests.
func (h *Handler) ListMyLeaveRequests(ctx context.Context, req gen.ListMyLeaveRequestsRequestObject) (gen.ListMyLeaveRequestsResponseObject, error) {
	uid, f, err := h.leaveUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	sid := ""
	if req.Params.StudentId != nil {
		sid = *req.Params.StudentId
	}
	list, err := h.leaveRequests.List(ctx, actorFrom(ctx), uid, sid)
	if f, ok := failLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.LeaveRequestList{Items: make([]gen.LeaveRequest, len(list))}
	for i, x := range list {
		out.Items[i] = toGenLeave(x)
	}
	return gen.ListMyLeaveRequests200JSONResponse(out), nil
}

// CreateMyLeaveRequest implements POST /me/leave-requests.
func (h *Handler) CreateMyLeaveRequest(ctx context.Context, req gen.CreateMyLeaveRequestRequestObject) (gen.CreateMyLeaveRequestResponseObject, error) {
	uid, f, err := h.leaveUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	if req.Body == nil {
		return leaveFail(validationProblem(crud.FieldErrors{{Field: "body", Code: "required", Message: "Send the request."}})), nil
	}
	day := func(d openapi_types.Date) string { return d.Format(crud.DateLayout) }
	x, err := h.leaveRequests.Create(ctx, actorFrom(ctx), uid, leave.Input{StudentID: req.Body.StudentId.String(),
		FirstDayAway: day(req.Body.FirstDayAway), LastDayAway: day(req.Body.LastDayAway), Reason: req.Body.Reason})
	if f, ok := failLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateMyLeaveRequest201JSONResponse(toGenLeave(x)), nil
}

// WithdrawMyLeaveRequest implements POST /me/leave-requests/{id}/withdraw.
func (h *Handler) WithdrawMyLeaveRequest(ctx context.Context, req gen.WithdrawMyLeaveRequestRequestObject) (gen.WithdrawMyLeaveRequestResponseObject, error) {
	uid, f, err := h.leaveUser(ctx)
	if err != nil {
		return nil, err
	}
	if f != nil {
		return *f, nil
	}
	access, ok := AccessFrom(ctx)
	if !ok {
		return nil, errNotConfigured
	}
	x, err := h.leaveRequests.Withdraw(ctx, actorFrom(ctx), access, uid, req.Id)
	if f, ok := failLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.WithdrawMyLeaveRequest200JSONResponse(toGenLeave(x)), nil
}
