package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/adm/onlineregistrations"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// OnlineRegistrationService is what the online registration operations need (onlineregistrations.Service satisfies it).
type OnlineRegistrationService interface {
	ListAudited(ctx context.Context, actor audit.Actor, q crud.ListQuery, f onlineregistrations.Filter) (crud.Page[onlineregistrations.Registration], error)
	View(ctx context.Context, actor audit.Actor, id string) (onlineregistrations.Registration, error)
	SetStatus(ctx context.Context, actor audit.Actor, id, status string) (onlineregistrations.Registration, error)
}

// WithOnlineRegistrations enables the /online-registrations operations.
func WithOnlineRegistrations(s OnlineRegistrationService) Option {
	return func(h *Handler) { h.onlineRegistrations = s }
}

func toGenOnlineRegistration(d onlineregistrations.Registration) gen.OnlineRegistration {
	return gen.OnlineRegistration{Id: mustUUID(d.ID), Reference: d.Reference, FirstName: d.FirstName, LastName: d.LastName, FullName: d.FullName,
		DateOfBirth: apiDate(d.DateOfBirth), Gender: d.Gender, GuardianName: d.GuardianName, GuardianPhone: d.GuardianPhone,
		ClassId: mustUUID(d.ClassID), ClassName: d.ClassName, YearId: mustUUID(d.YearID), YearName: d.YearName,
		Status: gen.OnlineRegistrationStatus(d.Status), ConsentGiven: d.ConsentGiven, SubmittedAt: d.SubmittedAt, UpdatedAt: d.UpdatedAt}
}

func orNotFound() gen.NotFoundApplicationProblemPlusJSONResponse {
	return gen.NotFoundApplicationProblemPlusJSONResponse(problemBody(http.StatusNotFound, "not_found", ""))
}

// ListOnlineRegistrations implements GET /online-registrations.
func (h *Handler) ListOnlineRegistrations(ctx context.Context, req gen.ListOnlineRegistrationsRequestObject) (gen.ListOnlineRegistrationsResponseObject, error) {
	if h.onlineRegistrations == nil {
		return nil, errNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, onlineregistrations.SortKeys, onlineregistrations.DefaultSort)
	if qerr != nil {
		return gen.ListOnlineRegistrations400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(qerr))}, nil
	}
	var f onlineregistrations.Filter
	var ferr crud.FieldErrors
	f.Status = str(req.Params.Status)
	oneOf(&ferr, "status", f.Status, onlineregistrations.Statuses...)
	if req.Params.ClassId != nil {
		f.ClassID = req.Params.ClassId.String()
	}
	if req.Params.YearId != nil {
		f.YearID = req.Params.YearId.String()
	}
	if len(ferr) > 0 {
		return gen.ListOnlineRegistrations400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(ferr))}, nil
	}
	p, err := h.onlineRegistrations.ListAudited(ctx, actorFrom(ctx), q, f)
	if err != nil {
		return nil, err
	}
	out := gen.OnlineRegistrationPage{Items: make([]gen.OnlineRegistration, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenOnlineRegistration(it)
	}
	return gen.ListOnlineRegistrations200JSONResponse(out), nil
}

// GetOnlineRegistration implements GET /online-registrations/{registrationId}.
func (h *Handler) GetOnlineRegistration(ctx context.Context, req gen.GetOnlineRegistrationRequestObject) (gen.GetOnlineRegistrationResponseObject, error) {
	if h.onlineRegistrations == nil {
		return nil, errNotConfigured
	}
	it, err := h.onlineRegistrations.View(ctx, actorFrom(ctx), req.RegistrationId.String())
	if errors.Is(err, resource.ErrNotFound) {
		return gen.GetOnlineRegistration404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: orNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetOnlineRegistration200JSONResponse(toGenOnlineRegistration(it)), nil
}

// SetOnlineRegistrationStatus implements PUT /online-registrations/{registrationId}/status.
func (h *Handler) SetOnlineRegistrationStatus(ctx context.Context, req gen.SetOnlineRegistrationStatusRequestObject) (gen.SetOnlineRegistrationStatusResponseObject, error) {
	if h.onlineRegistrations == nil {
		return nil, errNotConfigured
	}
	status := ""
	if req.Body != nil {
		status = string(req.Body.Status)
	}
	it, err := h.onlineRegistrations.SetStatus(ctx, actorFrom(ctx), req.RegistrationId.String(), status)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.SetOnlineRegistrationStatus400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, resource.ErrNotFound):
		return gen.SetOnlineRegistrationStatus404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: orNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.SetOnlineRegistrationStatus200JSONResponse(toGenOnlineRegistration(it)), nil
}
