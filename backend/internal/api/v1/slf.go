package apiv1

// Parent self-service (SLF-01 child profile, SLF-03 attendance calendar): written by hand. The middleware checks the
// slf permission of each operation (operationAccess; 403 without it); which child an account may see is decided by
// the service (stuscope.ChildOfAccount), and any other child answers 404.

import (
	"context"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// SelfService is the subset of selfservice.Service used by the handler.
type SelfService interface {
	ChildProfile(ctx context.Context, a audit.Actor, userID, studentID string) (selfservice.Profile, error)
	AttendanceCalendar(ctx context.Context, a audit.Actor, userID, studentID, month string) (selfservice.Calendar, error)
}

// WithSelfService enables GET /me/children/{studentId}/profile and GET /me/attendance-calendar. Without it they
// answer 501.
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

// GetMyChildAttendanceCalendar implements GET /me/attendance-calendar (SLF-03).
func (h *Handler) GetMyChildAttendanceCalendar(ctx context.Context, req gen.GetMyChildAttendanceCalendarRequestObject) (gen.GetMyChildAttendanceCalendarResponseObject, error) {
	if h.selfService == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyChildAttendanceCalendar401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	c, err := h.selfService.AttendanceCalendar(ctx, actorFrom(ctx), uid, req.Params.StudentId, req.Params.Month)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.GetMyChildAttendanceCalendar400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, selfservice.ErrNotFound):
		return gen.GetMyChildAttendanceCalendar404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	out := gen.MyAttendanceCalendar{StudentId: mustUUID(c.StudentID), Month: c.Month,
		Days: make([]gen.MyAttendanceDay, len(c.Days)), Absences: make([]gen.MyAbsenceReport, len(c.Absences)),
		Summary: gen.MyAttendanceSummary{Marked: c.Summary.Marked, Present: c.Summary.Present, Absent: c.Summary.Absent,
			Late: c.Summary.Late, Excused: c.Summary.Excused, HalfDay: c.Summary.HalfDay, Holiday: c.Summary.Holiday}}
	for i, d := range c.Days {
		out.Days[i] = gen.MyAttendanceDay{Date: openapi_types.Date{Time: d.Date}, StatusName: d.StatusName, ShortName: d.ShortName,
			Category: gen.MyAttendanceDayCategory(d.Category), Color: d.Color, EarlyCheckout: d.EarlyCheckout, Note: d.Note}
	}
	for i, a := range c.Absences {
		out.Absences[i] = gen.MyAbsenceReport{Code: a.Code, Reason: a.Reason, FirstDayAway: openapi_types.Date{Time: a.FirstDayAway},
			LastDayAway: openapi_types.Date{Time: a.LastDayAway}, Stage: gen.MyAbsenceReportStage(a.Stage)}
	}
	return gen.GetMyChildAttendanceCalendar200JSONResponse(out), nil
}
