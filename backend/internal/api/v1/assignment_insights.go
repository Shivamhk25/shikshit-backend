package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/asg/asginsights"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// Assignment insights (ASG-01): written by hand, read-only. The figures count published and closed, active
// assignments only; the lists take the same filters so a drill-down matches.

// AssignmentInsightsService is what the insights operations need (asginsights.Service satisfies it).
type AssignmentInsightsService interface {
	Dashboard(ctx context.Context, q asginsights.Query) (asginsights.Dashboard, error)
	Trend(ctx context.Context, q asginsights.Query) (asginsights.Trend, error)
}

// WithAssignmentInsights enables GET /assignment-insights/dashboard and /trend.
func WithAssignmentInsights(s AssignmentInsightsService) Option {
	return func(h *Handler) { h.assignmentInsights = s }
}

func init() {
	for _, op := range []string{"GetAssignmentInsightsDashboard", "GetAssignmentInsightsTrend"} {
		operationAccess[op] = struct{ Permission, Module string }{"asg.assignment_insights.view", "asg"}
	}
}

type asgInsightsFail gen.Problem

func (f asgInsightsFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f asgInsightsFail) VisitGetAssignmentInsightsDashboardResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f asgInsightsFail) VisitGetAssignmentInsightsTrendResponse(w http.ResponseWriter) error {
	return f.write(w)
}

func asgInsightsQuery(year, section, subject *openapi_types.UUID, from, to *openapi_types.Date) asginsights.Query {
	return asginsights.Query{YearID: derefString(uuidStrPtr(year)), From: derefString(dateStrPtr(from)), To: derefString(dateStrPtr(to)),
		ClassSectionID: derefString(uuidStrPtr(section)), SubjectID: derefString(uuidStrPtr(subject))}
}

func genAsgFigures(f asginsights.Figures) gen.AssignmentFigures {
	return gen.AssignmentFigures{Assignments: f.Assignments, Recipients: f.Recipients, Submitted: f.Submitted, Late: f.Late,
		PendingReview: f.PendingReview, Scored: f.Scored, SubmissionBp: f.SubmissionBp(), AverageScoreBp: f.AverageScoreBp()}
}

func genAsgSlices(in []asginsights.Slice) []gen.AssignmentSlice {
	out := make([]gen.AssignmentSlice, len(in))
	for i, s := range in {
		out[i] = gen.AssignmentSlice{Id: s.ID, Name: s.Name, Figures: genAsgFigures(s.Figures)}
	}
	return out
}

func genAsgTeacherSlices(in []asginsights.Slice) []gen.AssignmentTeacherSlice {
	out := make([]gen.AssignmentTeacherSlice, len(in))
	for i, s := range in {
		out[i] = gen.AssignmentTeacherSlice{Id: s.ID, Name: s.Name, Figures: genAsgFigures(s.Figures), Drafts: s.Drafts}
	}
	return out
}

func optDate(s string) *openapi_types.Date {
	if s == "" {
		return nil
	}
	return apiDatePtr(&s)
}

func failAsgInsights(err error) (asgInsightsFail, bool) {
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return asgInsightsFail(validationProblem(fe)), true
	}
	return asgInsightsFail{}, false
}

// GetAssignmentInsightsDashboard implements GET /assignment-insights/dashboard.
func (h *Handler) GetAssignmentInsightsDashboard(ctx context.Context, req gen.GetAssignmentInsightsDashboardRequestObject) (gen.GetAssignmentInsightsDashboardResponseObject, error) {
	if h.assignmentInsights == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	d, err := h.assignmentInsights.Dashboard(ctx, asgInsightsQuery(p.YearId, p.ClassSectionId, p.SubjectId, p.From, p.To))
	if fail, ok := failAsgInsights(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.AssignmentDashboard{YearId: mustUUID(d.YearID), YearName: d.YearName, From: optDate(d.From), To: optDate(d.To), Figures: genAsgFigures(d.Figures),
		ByClassSection: genAsgSlices(d.ByClassSection), ByTeacher: genAsgTeacherSlices(d.ByTeacher), BySubject: genAsgSlices(d.BySubject),
		Recent: make([]gen.AssignmentProgress, len(d.Recent))}
	for i, r := range d.Recent {
		out.Recent[i] = gen.AssignmentProgress{Id: mustUUID(r.ID), Code: r.Code, Title: r.Title, DueOn: apiDate(r.DueOn), Lifecycle: gen.AssignmentProgressLifecycle(r.Lifecycle),
			ClassName: r.ClassName, SectionName: r.SectionName, SubjectName: r.SubjectName, TeacherName: r.TeacherName, Figures: genAsgFigures(r.Figures)}
	}
	return gen.GetAssignmentInsightsDashboard200JSONResponse(out), nil
}

// GetAssignmentInsightsTrend implements GET /assignment-insights/trend.
func (h *Handler) GetAssignmentInsightsTrend(ctx context.Context, req gen.GetAssignmentInsightsTrendRequestObject) (gen.GetAssignmentInsightsTrendResponseObject, error) {
	if h.assignmentInsights == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	tr, err := h.assignmentInsights.Trend(ctx, asgInsightsQuery(p.YearId, p.ClassSectionId, p.SubjectId, p.From, p.To))
	if fail, ok := failAsgInsights(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetAssignmentInsightsTrend200JSONResponse(gen.AssignmentTrend{YearId: mustUUID(tr.YearID), YearName: tr.YearName, Months: genAsgSlices(tr.Months)}), nil
}
