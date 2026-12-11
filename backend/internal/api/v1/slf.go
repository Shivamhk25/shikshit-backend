package apiv1

// Parent and student self-service (SLF-01 child profile and photo, SLF-03 attendance calendar): written by hand. The
// middleware checks the slf permission of each operation (operationAccess; 403 without it); which student an account
// may see is decided by the service (stuscope.SelfOrChildOfAccount: its own student record or a linked child), and
// any other student answers 404.

import (
	"context"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/files"
)

// SelfService is the subset of selfservice.Service used by the handler.
type SelfService interface {
	ChildProfile(ctx context.Context, a audit.Actor, userID, studentID string) (selfservice.Profile, error)
	AttendanceCalendar(ctx context.Context, a audit.Actor, userID, studentID, month string) (selfservice.Calendar, error)
	MaySee(ctx context.Context, userID, studentID string) (bool, error)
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
		Gender:      gen.MyChildProfileGender(p.Gender),
		DateOfBirth: openapi_types.Date{Time: p.DateOfBirth}, Status: gen.MyChildProfileStatus(p.Status)}
	if p.Relation != nil {
		r := gen.MyChildProfileRelation(*p.Relation)
		out.Relation = &r
	}
	if p.AdmissionDate != nil {
		out.AdmissionDate = &openapi_types.Date{Time: *p.AdmissionDate}
	}
	if e := p.Enrollment; e != nil {
		out.Enrollment = &gen.MyChildEnrollment{YearName: e.YearName, ClassName: e.ClassName, SectionName: e.SectionName, RollNumber: e.RollNumber}
	}
	return gen.GetMyChildProfile200JSONResponse(out), nil
}

// GetMyChildPhoto implements GET /me/children/{studentId}/photo: the same child rule as the profile, then the link is
// signed and the view audited by the file service, exactly as GetStudentPhoto does.
func (h *Handler) GetMyChildPhoto(ctx context.Context, req gen.GetMyChildPhotoRequestObject) (gen.GetMyChildPhotoResponseObject, error) {
	if h.selfService == nil {
		return nil, errNotConfigured
	}
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyChildPhoto401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	ok, err := h.selfService.MaySee(ctx, uid, req.StudentId)
	if err != nil {
		return nil, err
	}
	if !ok {
		return gen.GetMyChildPhoto404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	}
	d, err := h.files.StudentPhoto(ctx, actorFrom(ctx), req.StudentId)
	switch {
	case errors.Is(err, files.ErrNotFound):
		return gen.GetMyChildPhoto404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetMyChildPhoto200JSONResponse{Url: d.URL, ExpiresAt: d.ExpiresAt}, nil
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
		if d.Leave != nil {
			l := gen.MyAttendanceDayLeave(*d.Leave)
			out.Days[i].Leave = &l
		}
	}
	for i, a := range c.Absences {
		out.Absences[i] = gen.MyAbsenceReport{Code: a.Code, Reason: a.Reason, FirstDayAway: openapi_types.Date{Time: a.FirstDayAway},
			LastDayAway: openapi_types.Date{Time: a.LastDayAway}, Stage: gen.MyAbsenceReportStage(a.Stage)}
	}
	return gen.GetMyChildAttendanceCalendar200JSONResponse(out), nil
}
