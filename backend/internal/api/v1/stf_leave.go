package apiv1

// STF-04 My leave (staff), written by hand. The middleware checks stf.my_leave.view / .create (403 without; Parent and
// Student roles do not hold them). Everything under /me works on the signed-in account only: the handlers pass the
// principal's user id to the service, which filters by it, so another person's request id answers 404. The all-staff
// list needs hrp.employee_leaves.view. Every read is audited by the service.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stf/leave"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// StaffLeaveService is what the staff leave operations need (leave.Service satisfies it).
type StaffLeaveService interface {
	Balances(ctx context.Context, a audit.Actor, userID string) ([]leave.Balance, error)
	List(ctx context.Context, a audit.Actor, userID string) ([]leave.Request, error)
	ListAll(ctx context.Context, a audit.Actor, status, userID string) ([]leave.Request, error)
	Create(ctx context.Context, a audit.Actor, userID string, in leave.Input) (leave.Request, error)
	Withdraw(ctx context.Context, a audit.Actor, access authz.Access, userID, id string) (leave.Request, error)
}

// WithStaffLeave enables the staff leave operations. Without it they answer 501.
func WithStaffLeave(s StaffLeaveService) Option { return func(h *Handler) { h.staffLeave = s } }

func init() {
	for op, perm := range map[string]string{
		"GetMyLeaveBalances": "stf.my_leave.view", "ListMyStaffLeaveRequests": "stf.my_leave.view",
		"CreateMyStaffLeaveRequest": "stf.my_leave.create", "WithdrawMyStaffLeaveRequest": "stf.my_leave.create",
		"ListStaffLeaveRequests": "hrp.employee_leaves.view",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "stf"}
	}
}

type staffLeaveFail gen.Problem

func (f staffLeaveFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f staffLeaveFail) VisitGetMyLeaveBalancesResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f staffLeaveFail) VisitListMyStaffLeaveRequestsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f staffLeaveFail) VisitCreateMyStaffLeaveRequestResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f staffLeaveFail) VisitWithdrawMyStaffLeaveRequestResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f staffLeaveFail) VisitListStaffLeaveRequestsResponse(w http.ResponseWriter) error {
	return f.write(w)
}

// failStaffLeave turns a service error into its problem answer; unknown errors come back as ok=false.
func failStaffLeave(err error) (staffLeaveFail, bool) {
	var fe crud.FieldErrors
	var ce leave.ConflictError
	var afo approvals.ForbiddenError
	switch {
	case err == nil:
		return staffLeaveFail{}, false
	case errors.Is(err, leave.ErrNotFound), errors.Is(err, approvals.ErrNotFound):
		return staffLeaveFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return staffLeaveFail(validationProblem(fe)), true
	case errors.As(err, &ce):
		return staffLeaveFail(problemBody(http.StatusConflict, ce.Code, ce.Message)), true
	case errors.As(err, &afo):
		return staffLeaveFail(problemBody(http.StatusForbidden, "permission_denied", afo.Message)), true
	}
	return staffLeaveFail{}, false
}

func toGenStaffLeave(x leave.Request) gen.StaffLeaveRequest {
	return gen.StaffLeaveRequest{Id: mustUUID(x.ID), UserId: mustUUID(x.UserID), StaffName: x.StaffName, LeaveTypeId: mustUUID(x.LeaveTypeID),
		LeaveType: x.LeaveType, FirstDay: apiDate(x.FirstDay), LastDay: apiDate(x.LastDay), HalfDay: x.HalfDay, Days: x.Days, Reason: x.Reason,
		Status: gen.StaffLeaveRequestStatus(x.Status), DecisionNote: x.DecisionNote, RequestedAt: x.RequestedAt, DecidedAt: x.DecidedAt}
}

func toGenStaffLeaveList(list []leave.Request) gen.StaffLeaveRequestList {
	out := gen.StaffLeaveRequestList{Items: make([]gen.StaffLeaveRequest, len(list))}
	for i, x := range list {
		out.Items[i] = toGenStaffLeave(x)
	}
	return out
}

// staffLeaveUser returns the signed-in account, or the answer to give.
func (h *Handler) staffLeaveUser(ctx context.Context) (string, *staffLeaveFail, error) {
	if h.staffLeave == nil {
		return "", nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		f := staffLeaveFail(slfUnauthenticated())
		return "", &f, nil
	}
	return uid, nil, nil
}

// GetMyLeaveBalances implements GET /me/staff-leave/balances.
func (h *Handler) GetMyLeaveBalances(ctx context.Context, _ gen.GetMyLeaveBalancesRequestObject) (gen.GetMyLeaveBalancesResponseObject, error) {
	uid, f, err := h.staffLeaveUser(ctx)
	if err != nil || f != nil {
		if f != nil {
			return *f, nil
		}
		return nil, err
	}
	list, err := h.staffLeave.Balances(ctx, actorFrom(ctx), uid)
	if f, ok := failStaffLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.LeaveBalanceList{Items: make([]gen.LeaveBalance, len(list))}
	for i, b := range list {
		out.Items[i] = gen.LeaveBalance{LeaveTypeId: mustUUID(b.LeaveTypeID), Code: b.Code, Name: b.Name, Year: b.Year,
			AnnualDays: b.AnnualDays, UsedDays: b.UsedDays, PendingDays: b.PendingDays, RemainingDays: b.RemainingDays}
	}
	return gen.GetMyLeaveBalances200JSONResponse(out), nil
}

// ListMyStaffLeaveRequests implements GET /me/staff-leave-requests.
func (h *Handler) ListMyStaffLeaveRequests(ctx context.Context, _ gen.ListMyStaffLeaveRequestsRequestObject) (gen.ListMyStaffLeaveRequestsResponseObject, error) {
	uid, f, err := h.staffLeaveUser(ctx)
	if err != nil || f != nil {
		if f != nil {
			return *f, nil
		}
		return nil, err
	}
	list, err := h.staffLeave.List(ctx, actorFrom(ctx), uid)
	if f, ok := failStaffLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.ListMyStaffLeaveRequests200JSONResponse(toGenStaffLeaveList(list)), nil
}

// CreateMyStaffLeaveRequest implements POST /me/staff-leave-requests.
func (h *Handler) CreateMyStaffLeaveRequest(ctx context.Context, req gen.CreateMyStaffLeaveRequestRequestObject) (gen.CreateMyStaffLeaveRequestResponseObject, error) {
	uid, f, err := h.staffLeaveUser(ctx)
	if err != nil || f != nil {
		if f != nil {
			return *f, nil
		}
		return nil, err
	}
	if req.Body == nil {
		return staffLeaveFail(validationProblem(crud.FieldErrors{{Field: "body", Code: "required", Message: "Send the request."}})), nil
	}
	b := req.Body
	x, err := h.staffLeave.Create(ctx, actorFrom(ctx), uid, leave.Input{LeaveTypeID: b.LeaveTypeId.String(), FirstDay: b.FirstDay.Format(crud.DateLayout),
		LastDay: b.LastDay.Format(crud.DateLayout), HalfDay: b.HalfDay != nil && *b.HalfDay, Reason: b.Reason})
	if f, ok := failStaffLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateMyStaffLeaveRequest201JSONResponse(toGenStaffLeave(x)), nil
}

// WithdrawMyStaffLeaveRequest implements POST /me/staff-leave-requests/{id}/withdraw.
func (h *Handler) WithdrawMyStaffLeaveRequest(ctx context.Context, req gen.WithdrawMyStaffLeaveRequestRequestObject) (gen.WithdrawMyStaffLeaveRequestResponseObject, error) {
	uid, f, err := h.staffLeaveUser(ctx)
	if err != nil || f != nil {
		if f != nil {
			return *f, nil
		}
		return nil, err
	}
	access, ok := AccessFrom(ctx)
	if !ok {
		return nil, errNotConfigured
	}
	x, err := h.staffLeave.Withdraw(ctx, actorFrom(ctx), access, uid, req.Id)
	if f, ok := failStaffLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.WithdrawMyStaffLeaveRequest200JSONResponse(toGenStaffLeave(x)), nil
}

// ListStaffLeaveRequests implements GET /staff-leave-requests.
func (h *Handler) ListStaffLeaveRequests(ctx context.Context, req gen.ListStaffLeaveRequestsRequestObject) (gen.ListStaffLeaveRequestsResponseObject, error) {
	if _, f, err := h.staffLeaveUser(ctx); err != nil || f != nil {
		if f != nil {
			return *f, nil
		}
		return nil, err
	}
	status, userID := "", ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}
	if req.Params.UserId != nil {
		userID = req.Params.UserId.String()
	}
	list, err := h.staffLeave.ListAll(ctx, actorFrom(ctx), status, userID)
	if f, ok := failStaffLeave(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.ListStaffLeaveRequests200JSONResponse(toGenStaffLeaveList(list)), nil
}
