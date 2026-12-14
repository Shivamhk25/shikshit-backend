package apiv1

// Parent and student homework (SLF-05): written by hand. The middleware checks the slf permission of each operation
// (403 without it); which student and which assignment are decided by the service (stuscope.SelfOrChildOfAccount and
// the child's current class section), and anything else answers 404.

import (
	"context"
	"errors"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/homework"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// HomeworkService is the subset of homework.Service used by the handler.
type HomeworkService interface {
	List(ctx context.Context, a audit.Actor, userID, studentID, status string) ([]homework.Assignment, error)
	Get(ctx context.Context, a audit.Actor, userID, studentID, assignmentID string) (homework.Assignment, error)
	Submit(ctx context.Context, a audit.Actor, userID, studentID, assignmentID, text string) (homework.Assignment, error)
}

// WithHomework enables GET /me/assignments, GET /me/assignments/{id} and PUT /me/assignments/{id}/submission.
// Without it they answer 501.
func WithHomework(s HomeworkService) Option { return func(h *Handler) { h.homework = s } }

func toGenMySubmission(s *homework.Submission) *gen.MySubmission {
	if s == nil {
		return nil
	}
	return &gen.MySubmission{Status: gen.MySubmissionStatus(s.Status), SubmittedAt: s.SubmittedAt, Late: s.Late,
		Score: s.Score, MaxScore: s.MaxScore, Feedback: s.Feedback, Text: s.Text}
}

func myDueOn(d string) openapi_types.Date {
	t, _ := time.Parse(crud.DateLayout, d)
	return openapi_types.Date{Time: t}
}

func toGenMyAssignment(a homework.Assignment) gen.MyAssignment {
	return gen.MyAssignment{Id: mustUUID(a.ID), Title: a.Title, SubjectName: a.SubjectName, DueOn: myDueOn(a.DueOn),
		AllowLate: a.AllowLate, AllowChanges: a.AllowChanges, Instructions: a.Instructions, Submission: toGenMySubmission(a.Submission)}
}

// ListMyAssignments implements GET /me/assignments (SLF-05).
func (h *Handler) ListMyAssignments(ctx context.Context, req gen.ListMyAssignmentsRequestObject) (gen.ListMyAssignmentsResponseObject, error) {
	if h.homework == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.ListMyAssignments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	list, err := h.homework.List(ctx, actorFrom(ctx), uid, req.Params.StudentId, str(req.Params.Status))
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.ListMyAssignments400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, homework.ErrNotFound):
		return gen.ListMyAssignments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	out := gen.MyAssignments{Items: make([]gen.MyAssignmentSummary, len(list))}
	for i, a := range list {
		g := toGenMyAssignment(a)
		out.Items[i] = gen.MyAssignmentSummary{Id: g.Id, Title: g.Title, SubjectName: g.SubjectName, DueOn: g.DueOn,
			AllowLate: g.AllowLate, AllowChanges: g.AllowChanges, Submission: g.Submission}
	}
	return gen.ListMyAssignments200JSONResponse(out), nil
}

// GetMyAssignment implements GET /me/assignments/{assignmentId} (SLF-05).
func (h *Handler) GetMyAssignment(ctx context.Context, req gen.GetMyAssignmentRequestObject) (gen.GetMyAssignmentResponseObject, error) {
	if h.homework == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyAssignment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	a, err := h.homework.Get(ctx, actorFrom(ctx), uid, req.Params.StudentId, req.AssignmentId)
	switch {
	case errors.Is(err, homework.ErrNotFound):
		return gen.GetMyAssignment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetMyAssignment200JSONResponse(toGenMyAssignment(a)), nil
}

// SubmitMyAssignment implements PUT /me/assignments/{assignmentId}/submission (SLF-05).
func (h *Handler) SubmitMyAssignment(ctx context.Context, req gen.SubmitMyAssignmentRequestObject) (gen.SubmitMyAssignmentResponseObject, error) {
	if h.homework == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.SubmitMyAssignment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	if req.Body == nil {
		return gen.SubmitMyAssignment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(problemBody(http.StatusBadRequest, "invalid_body", "Send studentId and text."))}, nil
	}
	a, err := h.homework.Submit(ctx, actorFrom(ctx), uid, req.Body.StudentId, req.AssignmentId, req.Body.Text)
	conflict := func(code, detail string) gen.SubmitMyAssignmentResponseObject {
		return gen.SubmitMyAssignment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(problemBody(http.StatusConflict, code, detail))}
	}
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.SubmitMyAssignment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, homework.ErrNotFound):
		return gen.SubmitMyAssignment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case errors.Is(err, homework.ErrAlreadyScored):
		return conflict("already_scored", "The teacher has already scored this work, so it cannot be replaced."), nil
	case errors.Is(err, homework.ErrChangesNotAllowed):
		return conflict("changes_not_allowed", "This assignment does not allow work to be changed once it is handed in."), nil
	case errors.Is(err, homework.ErrClosed):
		return conflict("closed", "This assignment no longer takes work."), nil
	case err != nil:
		return nil, err
	}
	return gen.SubmitMyAssignment200JSONResponse(toGenMyAssignment(a)), nil
}
