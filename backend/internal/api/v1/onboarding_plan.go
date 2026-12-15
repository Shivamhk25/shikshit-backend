package apiv1

import (
	"context"
	"errors"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/onb/plan"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// OnboardingPlanService is what the onboarding plan operations need (plan.Service satisfies it).
type OnboardingPlanService interface {
	Plan(ctx context.Context) (plan.Plan, error)
	Seed(ctx context.Context, actor audit.Actor) (plan.Plan, error)
	List(ctx context.Context, f plan.Filter) ([]plan.Task, error)
	Get(ctx context.Context, id string) (plan.Task, error)
	Update(ctx context.Context, actor audit.Actor, id string, in plan.Update) (plan.Task, error)
}

// WithOnboardingPlan enables the /onboarding/plan and /onboarding/tasks operations.
func WithOnboardingPlan(s OnboardingPlanService) Option { return func(h *Handler) { h.onbPlan = s } }

// mayPlan says whether the caller holds onb.tasks institute-wide: the plan shows every domain's progress. Narrower
// grants (own tasks) use the task operations only.
func mayPlan(ctx context.Context) bool {
	a, ok := AccessFrom(ctx)
	return ok && contains(a.Effective.Scopes["onb.tasks"], authz.ScopeTenant)
}

func toGenPlan(p plan.Plan) gen.OnboardingPlan {
	out := gen.OnboardingPlan{Seeded: p.Seeded, Total: p.Total, Done: p.Done, Percent: p.Percent, Domains: make([]gen.OnboardingPlanDomain, len(p.Domains))}
	for i, d := range p.Domains {
		g := gen.OnboardingPlanDomain{Id: d.ID, Title: d.Title, Status: gen.OnboardingPlanDomainStatus(d.Status), Tasks: d.Tasks, Done: d.Done,
			Percent: d.Percent, OwnerId: optUUID(d.OwnerID), BlockerText: d.BlockerText, WaitingFor: make([]gen.ControlTowerBlocker, len(d.WaitingFor))}
		for j, b := range d.WaitingFor {
			g.WaitingFor[j] = gen.ControlTowerBlocker{Id: b.ID, Title: b.Title}
		}
		g.DueDate = taskDate(d.DueDate)
		out.Domains[i] = g
	}
	return out
}

func taskDate(s *string) *openapi_types.Date {
	if s == nil {
		return nil
	}
	t, err := time.Parse("2006-01-02", *s)
	if err != nil {
		return nil
	}
	return &openapi_types.Date{Time: t}
}

func toGenTask(t plan.Task) gen.OnboardingTask {
	return gen.OnboardingTask{Id: mustUUID(t.ID), Domain: t.Domain, Title: t.Title, Status: gen.OnboardingTaskStatus(t.Status), Overdue: t.Overdue,
		AssigneeId: optUUID(t.AssigneeID), AssigneeName: t.AssigneeName, DueDate: taskDate(t.DueDate), BlockerText: t.BlockerText,
		DependsOnId: optUUID(t.DependsOnID), WaitingFor: t.WaitingFor, CompletedAt: t.CompletedAt}
}

// GetOnboardingPlan implements GET /onboarding/plan.
func (h *Handler) GetOnboardingPlan(ctx context.Context, _ gen.GetOnboardingPlanRequestObject) (gen.GetOnboardingPlanResponseObject, error) {
	if h.onbPlan == nil {
		return nil, errNotConfigured
	}
	if !mayPlan(ctx) {
		return gen.GetOnboardingPlan403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbiddenProblem()}, nil
	}
	p, err := h.onbPlan.Plan(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetOnboardingPlan200JSONResponse(toGenPlan(p)), nil
}

// SeedOnboardingPlan implements POST /onboarding/plan/seed.
func (h *Handler) SeedOnboardingPlan(ctx context.Context, _ gen.SeedOnboardingPlanRequestObject) (gen.SeedOnboardingPlanResponseObject, error) {
	if h.onbPlan == nil {
		return nil, errNotConfigured
	}
	if !mayPlan(ctx) {
		return gen.SeedOnboardingPlan403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbiddenProblem()}, nil
	}
	p, err := h.onbPlan.Seed(ctx, actorFrom(ctx))
	if err != nil {
		return nil, err
	}
	return gen.SeedOnboardingPlan200JSONResponse(toGenPlan(p)), nil
}

// ListOnboardingTasks implements GET /onboarding/tasks.
func (h *Handler) ListOnboardingTasks(ctx context.Context, req gen.ListOnboardingTasksRequestObject) (gen.ListOnboardingTasksResponseObject, error) {
	if h.onbPlan == nil {
		return nil, errNotConfigured
	}
	f := plan.Filter{Mine: req.Params.Mine != nil && *req.Params.Mine}
	if req.Params.Domain != nil {
		f.Domain = *req.Params.Domain
	}
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
	}
	if p, ok := PrincipalFrom(ctx); ok {
		f.Who = p.UserID
	}
	ts, err := h.onbPlan.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := gen.OnboardingTaskList{Items: make([]gen.OnboardingTask, len(ts))}
	for i, t := range ts {
		out.Items[i] = toGenTask(t)
	}
	return gen.ListOnboardingTasks200JSONResponse(out), nil
}

// GetOnboardingTask implements GET /onboarding/tasks/{id}.
func (h *Handler) GetOnboardingTask(ctx context.Context, req gen.GetOnboardingTaskRequestObject) (gen.GetOnboardingTaskResponseObject, error) {
	if h.onbPlan == nil {
		return nil, errNotConfigured
	}
	t, err := h.onbPlan.Get(ctx, req.Id.String())
	switch {
	case errors.Is(err, plan.ErrNotFound):
		return gen.GetOnboardingTask404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundBody()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetOnboardingTask200JSONResponse(toGenTask(t)), nil
}

// UpdateOnboardingTask implements PUT /onboarding/tasks/{id}.
func (h *Handler) UpdateOnboardingTask(ctx context.Context, req gen.UpdateOnboardingTaskRequestObject) (gen.UpdateOnboardingTaskResponseObject, error) {
	if h.onbPlan == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.UpdateOnboardingTask400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badBody("A request body is required.")}, nil
	}
	in := plan.Update{Status: string(req.Body.Status), BlockerText: req.Body.BlockerText}
	if req.Body.AssigneeId != nil {
		s := req.Body.AssigneeId.String()
		in.AssigneeID = &s
	}
	if req.Body.DueDate != nil {
		s := req.Body.DueDate.Format("2006-01-02")
		in.DueDate = &s
	}
	t, err := h.onbPlan.Update(ctx, actorFrom(ctx), req.Id.String(), in)
	var fe crud.FieldErrors
	var blocked plan.Blocked
	switch {
	case errors.As(err, &fe):
		return gen.UpdateOnboardingTask400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, plan.ErrNotFound):
		return gen.UpdateOnboardingTask404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundBody()}, nil
	case errors.Is(err, plan.ErrForbidden):
		return gen.UpdateOnboardingTask403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbiddenProblem()}, nil
	case errors.As(err, &blocked):
		p := problemBody(http.StatusConflict, "blocked", blocked.Reason)
		return gen.UpdateOnboardingTask409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(p)}, nil
	case err != nil:
		return nil, err
	}
	return gen.UpdateOnboardingTask200JSONResponse(toGenTask(t)), nil
}
