package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/entranceresults"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// EntranceResultService is what the entrance exam result operations need (entranceresults.Service satisfies it).
type EntranceResultService interface {
	ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f entranceresults.Filter) (crud.Page[entranceresults.Result], error)
	View(ctx context.Context, a audit.Actor, registrationID string) (entranceresults.Result, error)
	GetSheet(ctx context.Context, examID string) (entranceresults.Sheet, error)
	Save(ctx context.Context, a audit.Actor, examID string, entries []entranceresults.Entry) (entranceresults.Sheet, error)
	Publish(ctx context.Context, a audit.Actor, examID string) (entranceresults.Sheet, error)
	Correct(ctx context.Context, a audit.Actor, registrationID string, e entranceresults.Entry, reason string) (entranceresults.Result, error)
}

// WithEntranceResults enables the /entrance-exam-results operations.
func WithEntranceResults(s EntranceResultService) Option {
	return func(h *Handler) { h.entranceResults = s }
}

func init() {
	for op, perm := range map[string]string{
		"ListEntranceExamResults": "exm.entrance_exam_results.view", "GetEntranceExamResult": "exm.entrance_exam_results.view",
		"GetEntranceExamResultSheet": "exm.entrance_exam_results.view",
		"SaveEntranceExamResults":    "exm.entrance_exam_results.create",
		"PublishEntranceExamResults": "exm.entrance_exam_results.edit", "CorrectEntranceExamResult": "exm.entrance_exam_results.edit",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "exm"}
	}
}

// entranceResultFail is the error answer shared by the entrance exam result operations.
type entranceResultFail gen.Problem

func (f entranceResultFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f entranceResultFail) VisitListEntranceExamResultsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceResultFail) VisitGetEntranceExamResultResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceResultFail) VisitGetEntranceExamResultSheetResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceResultFail) VisitSaveEntranceExamResultsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceResultFail) VisitPublishEntranceExamResultsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f entranceResultFail) VisitCorrectEntranceExamResultResponse(w http.ResponseWriter) error {
	return f.write(w)
}

// failEntranceResult turns a service error into its problem answer; unknown errors come back as ok=false.
func failEntranceResult(err error) (entranceResultFail, bool) {
	var fe crud.FieldErrors
	var ce entranceresults.ConflictError
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return entranceResultFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return entranceResultFail(validationProblem(fe)), true
	case errors.As(err, &ce):
		return entranceResultFail(problemBody(http.StatusConflict, ce.Code, ce.Message)), true
	}
	return entranceResultFail{}, false
}

func toGenEntranceResult(x entranceresults.Result) gen.EntranceExamResult {
	return gen.EntranceExamResult{
		RegistrationId: mustUUID(x.RegistrationID), EntranceExamId: mustUUID(x.EntranceExamID), RollNumber: x.RollNumber,
		ApplicationNumber: x.ApplicationNumber, ApplicantName: x.ApplicantName, ClassName: x.ClassName, Absent: x.Absent, Marks: x.Marks,
		Rank: x.Rank, Outcome: gen.EntranceExamOutcome(x.Outcome), Qualified: x.Qualified, CorrectionCount: x.CorrectionCount, LastCorrectedAt: x.LastCorrectedAt,
	}
}

func toGenEntranceSheet(s entranceresults.Sheet) gen.EntranceExamResultSheet {
	return gen.EntranceExamResultSheet{
		EntranceExamId: mustUUID(s.EntranceExamID), Code: s.Code, Title: s.Title, MaxMarks: s.MaxMarks, PassingMarks: s.PassingMarks,
		Published: s.Published, PublishedAt: s.PublishedAt, Candidates: s.Candidates, Pending: s.Pending, Absent: s.Absent,
		Qualified: s.Qualified, NotQualified: s.NotQualified,
	}
}

// ListEntranceExamResults implements GET /entrance-exam-results.
func (h *Handler) ListEntranceExamResults(ctx context.Context, req gen.ListEntranceExamResultsRequestObject) (gen.ListEntranceExamResultsResponseObject, error) {
	if h.entranceResults == nil {
		return nil, errNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, entranceresults.SortKeys, entranceresults.DefaultSort)
	if qerr != nil {
		return entranceResultFail(validationProblem(qerr)), nil
	}
	f := entranceresults.Filter{EntranceExamID: req.Params.EntranceExamId.String()}
	if req.Params.Outcome != nil {
		f.Outcome = string(*req.Params.Outcome)
		var fe crud.FieldErrors
		oneOf(&fe, "outcome", f.Outcome, entranceresults.OutcomePending, entranceresults.OutcomeAbsent, entranceresults.OutcomeQualified, entranceresults.OutcomeNotQualified)
		if len(fe) > 0 {
			return entranceResultFail(validationProblem(fe)), nil
		}
	}
	p, err := h.entranceResults.ListAudited(ctx, actorFrom(ctx), q, f)
	if err != nil {
		return nil, err
	}
	out := gen.EntranceExamResultPage{Items: make([]gen.EntranceExamResult, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenEntranceResult(it)
	}
	return gen.ListEntranceExamResults200JSONResponse(out), nil
}

// GetEntranceExamResult implements GET /entrance-exam-results/{registrationId}.
func (h *Handler) GetEntranceExamResult(ctx context.Context, req gen.GetEntranceExamResultRequestObject) (gen.GetEntranceExamResultResponseObject, error) {
	if h.entranceResults == nil {
		return nil, errNotConfigured
	}
	x, err := h.entranceResults.View(ctx, actorFrom(ctx), req.RegistrationId.String())
	if f, ok := failEntranceResult(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetEntranceExamResult200JSONResponse(toGenEntranceResult(x)), nil
}

// GetEntranceExamResultSheet implements GET /entrance-exam-result-sheets/{entranceExamId}.
func (h *Handler) GetEntranceExamResultSheet(ctx context.Context, req gen.GetEntranceExamResultSheetRequestObject) (gen.GetEntranceExamResultSheetResponseObject, error) {
	if h.entranceResults == nil {
		return nil, errNotConfigured
	}
	s, err := h.entranceResults.GetSheet(ctx, req.EntranceExamId.String())
	if f, ok := failEntranceResult(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetEntranceExamResultSheet200JSONResponse(toGenEntranceSheet(s)), nil
}

// SaveEntranceExamResults implements PUT /entrance-exam-results.
func (h *Handler) SaveEntranceExamResults(ctx context.Context, req gen.SaveEntranceExamResultsRequestObject) (gen.SaveEntranceExamResultsResponseObject, error) {
	if h.entranceResults == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return entranceResultFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	entries := make([]entranceresults.Entry, len(req.Body.Items))
	for i, it := range req.Body.Items {
		entries[i] = entranceresults.Entry{RegistrationID: it.RegistrationId.String(), Absent: it.Absent, Marks: it.Marks}
	}
	s, err := h.entranceResults.Save(ctx, actorFrom(ctx), req.Body.EntranceExamId.String(), entries)
	if f, ok := failEntranceResult(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SaveEntranceExamResults200JSONResponse(toGenEntranceSheet(s)), nil
}

// PublishEntranceExamResults implements POST /entrance-exam-result-sheets/{entranceExamId}/publish.
func (h *Handler) PublishEntranceExamResults(ctx context.Context, req gen.PublishEntranceExamResultsRequestObject) (gen.PublishEntranceExamResultsResponseObject, error) {
	if h.entranceResults == nil {
		return nil, errNotConfigured
	}
	s, err := h.entranceResults.Publish(ctx, actorFrom(ctx), req.EntranceExamId.String())
	if f, ok := failEntranceResult(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.PublishEntranceExamResults200JSONResponse(toGenEntranceSheet(s)), nil
}

// CorrectEntranceExamResult implements POST /entrance-exam-results/{registrationId}/correct.
func (h *Handler) CorrectEntranceExamResult(ctx context.Context, req gen.CorrectEntranceExamResultRequestObject) (gen.CorrectEntranceExamResultResponseObject, error) {
	if h.entranceResults == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return entranceResultFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	e := entranceresults.Entry{Absent: req.Body.Absent, Marks: req.Body.Marks}
	x, err := h.entranceResults.Correct(ctx, actorFrom(ctx), req.RegistrationId.String(), e, req.Body.Reason)
	if f, ok := failEntranceResult(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CorrectEntranceExamResult200JSONResponse(toGenEntranceResult(x)), nil
}
