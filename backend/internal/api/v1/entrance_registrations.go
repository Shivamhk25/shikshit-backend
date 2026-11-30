package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/entranceregistrations"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// EntranceRegistrationService is what the entrance exam registration operations need (entranceregistrations.Service
// satisfies it).
type EntranceRegistrationService interface {
	ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f entranceregistrations.Filter) (crud.Page[entranceregistrations.Registration], error)
	View(ctx context.Context, a audit.Actor, id string) (entranceregistrations.Registration, error)
	Register(ctx context.Context, a audit.Actor, examID string, applicantIDs []string) (entranceregistrations.Result, error)
	Withdraw(ctx context.Context, a audit.Actor, id string) (entranceregistrations.Registration, error)
}

// WithEntranceRegistrations enables the /entrance-exam-registrations operations.
func WithEntranceRegistrations(s EntranceRegistrationService) Option {
	return func(h *Handler) { h.entranceRegistrations = s }
}

func init() {
	for op, perm := range map[string]string{
		"ListEntranceExamRegistrations": "exm.entrance_exam_registrations.view", "GetEntranceExamRegistration": "exm.entrance_exam_registrations.view",
		"CreateEntranceExamRegistrations": "exm.entrance_exam_registrations.create", "WithdrawEntranceExamRegistration": "exm.entrance_exam_registrations.edit",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "exm"}
	}
}

// entranceRegFail is the error answer shared by the entrance exam registration operations.
type entranceRegFail gen.Problem

func (f entranceRegFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f entranceRegFail) VisitListEntranceExamRegistrationsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceRegFail) VisitCreateEntranceExamRegistrationsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceRegFail) VisitGetEntranceExamRegistrationResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceRegFail) VisitWithdrawEntranceExamRegistrationResponse(w http.ResponseWriter) error {
	return f.write(w)
}

// failEntranceReg turns a service error into its problem answer; unknown errors come back as ok=false.
func failEntranceReg(err error) (entranceRegFail, bool) {
	var fe crud.FieldErrors
	var ce entranceregistrations.ConflictError
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return entranceRegFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return entranceRegFail(validationProblem(fe)), true
	case errors.As(err, &ce):
		return entranceRegFail(problemBody(http.StatusConflict, ce.Code, ce.Message)), true
	}
	return entranceRegFail{}, false
}

func toGenEntranceReg(x entranceregistrations.Registration) gen.EntranceExamRegistration {
	return gen.EntranceExamRegistration{
		Id: mustUUID(x.ID), EntranceExamId: mustUUID(x.EntranceExamID), EntranceExamCode: x.EntranceExamCode, EntranceExamTitle: x.EntranceExamTitle,
		ExamDate: apiDate(x.ExamDate), RollNumber: x.RollNumber, StudentRegistrationId: mustUUID(x.StudentRegistrationID),
		ApplicationNumber: x.ApplicationNumber, ApplicantName: x.ApplicantName, ClassId: mustUUID(x.ClassID), ClassName: x.ClassName,
		Status: gen.EntranceExamRegistrationStatus(x.Status), WithdrawnAt: x.WithdrawnAt, CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt,
	}
}

// ListEntranceExamRegistrations implements GET /entrance-exam-registrations.
func (h *Handler) ListEntranceExamRegistrations(ctx context.Context, req gen.ListEntranceExamRegistrationsRequestObject) (gen.ListEntranceExamRegistrationsResponseObject, error) {
	if h.entranceRegistrations == nil {
		return nil, errNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, entranceregistrations.SortKeys, entranceregistrations.DefaultSort)
	if qerr != nil {
		return entranceRegFail(validationProblem(qerr)), nil
	}
	f := entranceregistrations.Filter{EntranceExamID: derefString(uuidStrPtr(req.Params.EntranceExamId))}
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
		var fe crud.FieldErrors
		oneOf(&fe, "status", f.Status, entranceregistrations.StatusRegistered, entranceregistrations.StatusWithdrawn)
		if len(fe) > 0 {
			return entranceRegFail(validationProblem(fe)), nil
		}
	}
	p, err := h.entranceRegistrations.ListAudited(ctx, actorFrom(ctx), q, f)
	if err != nil {
		return nil, err
	}
	out := gen.EntranceExamRegistrationPage{Items: make([]gen.EntranceExamRegistration, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenEntranceReg(it)
	}
	return gen.ListEntranceExamRegistrations200JSONResponse(out), nil
}

// CreateEntranceExamRegistrations implements POST /entrance-exam-registrations.
func (h *Handler) CreateEntranceExamRegistrations(ctx context.Context, req gen.CreateEntranceExamRegistrationsRequestObject) (gen.CreateEntranceExamRegistrationsResponseObject, error) {
	if h.entranceRegistrations == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return entranceRegFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	ids := make([]string, len(req.Body.StudentRegistrationIds))
	for i, id := range req.Body.StudentRegistrationIds {
		ids[i] = id.String()
	}
	res, err := h.entranceRegistrations.Register(ctx, actorFrom(ctx), req.Body.EntranceExamId.String(), ids)
	if f, ok := failEntranceReg(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.EntranceExamRegistrationBatch{Items: make([]gen.EntranceExamRegistration, len(res.Items)), Created: res.Created, ReRegistered: res.Reregistered, AlreadyRegistered: res.Existing}
	for i, it := range res.Items {
		out.Items[i] = toGenEntranceReg(it)
	}
	return gen.CreateEntranceExamRegistrations200JSONResponse(out), nil
}

// GetEntranceExamRegistration implements GET /entrance-exam-registrations/{entranceRegistrationId}.
func (h *Handler) GetEntranceExamRegistration(ctx context.Context, req gen.GetEntranceExamRegistrationRequestObject) (gen.GetEntranceExamRegistrationResponseObject, error) {
	if h.entranceRegistrations == nil {
		return nil, errNotConfigured
	}
	x, err := h.entranceRegistrations.View(ctx, actorFrom(ctx), req.EntranceRegistrationId.String())
	if f, ok := failEntranceReg(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetEntranceExamRegistration200JSONResponse(toGenEntranceReg(x)), nil
}

// WithdrawEntranceExamRegistration implements POST /entrance-exam-registrations/{entranceRegistrationId}/withdraw.
func (h *Handler) WithdrawEntranceExamRegistration(ctx context.Context, req gen.WithdrawEntranceExamRegistrationRequestObject) (gen.WithdrawEntranceExamRegistrationResponseObject, error) {
	if h.entranceRegistrations == nil {
		return nil, errNotConfigured
	}
	x, err := h.entranceRegistrations.Withdraw(ctx, actorFrom(ctx), req.EntranceRegistrationId.String())
	if f, ok := failEntranceReg(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.WithdrawEntranceExamRegistration200JSONResponse(toGenEntranceReg(x)), nil
}
