package apiv1

// Parent self-service (SLF-01 child profile): written by hand. The operation is
// x-authenticated; which child an account may see is decided by the service (stuscope.ChildOfAccount), and any other
// child answers 404.

import (
	"context"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
)

// SelfService is the subset of selfservice.Service used by the handler.
type SelfService interface {
	ChildProfile(ctx context.Context, a audit.Actor, userID, studentID string) (selfservice.Profile, error)
}

// WithSelfService enables GET /me/children/{studentId}/profile. Without it it answers 501.
func WithSelfService(s SelfService) Option { return func(h *Handler) { h.selfService = s } }

func slfUnauthenticated() gen.Problem {
	return problemBody(http.StatusUnauthorized, "unauthenticated", "Sign in again.")
}

func slfNotFound() gen.NotFoundApplicationProblemPlusJSONResponse {
	return gen.NotFoundApplicationProblemPlusJSONResponse(problemBody(http.StatusNotFound, "not_found", ""))
}

// GetMyChildProfile implements GET /me/children/{studentId}/profile (SLF-01).
func (h *Handler) GetMyChildProfile(ctx context.Context, req gen.GetMyChildProfileRequestObject) (gen.GetMyChildProfileResponseObject, error) {
	if h.selfService == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyChildProfile401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	p, err := h.selfService.ChildProfile(ctx, actorFrom(ctx), uid, req.StudentId)
	switch {
	case errors.Is(err, selfservice.ErrNotFound):
		return gen.GetMyChildProfile404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	out := gen.MyChildProfile{StudentId: mustUUID(p.StudentID), Name: p.Name, RegistrationCode: p.RegistrationCode,
		Relation: gen.MyChildProfileRelation(p.Relation), Gender: gen.MyChildProfileGender(p.Gender),
		DateOfBirth: openapi_types.Date{Time: p.DateOfBirth}, Status: gen.MyChildProfileStatus(p.Status)}
	if p.AdmissionDate != nil {
		out.AdmissionDate = &openapi_types.Date{Time: *p.AdmissionDate}
	}
	if e := p.Enrollment; e != nil {
		out.Enrollment = &gen.MyChildEnrollment{YearName: e.YearName, ClassName: e.ClassName, SectionName: e.SectionName, RollNumber: e.RollNumber}
	}
	return gen.GetMyChildProfile200JSONResponse(out), nil
}
