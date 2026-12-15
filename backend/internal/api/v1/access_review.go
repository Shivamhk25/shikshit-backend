package apiv1

import (
	"context"
	"errors"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/accessreview"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// loginNetworkPermission unmasks IP address and user agent in the login history.
const loginNetworkPermission = "iam.login_network.view"

// AccessReviewService is what the IAM-04 operations need (accessreview.Service satisfies it).
type AccessReviewService interface {
	ListEvents(ctx context.Context, a audit.Actor, q crud.ListQuery, f accessreview.EventFilter, network bool) (crud.Page[accessreview.Event], error)
	List(ctx context.Context, a audit.Actor, q crud.ListQuery, f accessreview.ReviewFilter) (crud.Page[accessreview.Review], error)
	Decide(ctx context.Context, a audit.Actor, userID, decision string, note *string) (accessreview.Decision, error)
}

// WithAccessReview enables the login history and access review operations (IAM-04).
func WithAccessReview(s AccessReviewService) Option { return func(h *Handler) { h.accessReview = s } }

func init() {
	operationAccess["ListLoginHistory"] = struct{ Permission, Module string }{"iam.access_review.view", "iam"}
	operationAccess["ListAccessReview"] = struct{ Permission, Module string }{"iam.access_review.view", "iam"}
	operationAccess["DecideAccessReview"] = struct{ Permission, Module string }{"iam.access_review.decide", "iam"}
}

var loginSorts = crud.Sorts{"time": "e.occurred_at"}

// ListLoginHistory implements GET /login-history.
func (h *Handler) ListLoginHistory(ctx context.Context, req gen.ListLoginHistoryRequestObject) (gen.ListLoginHistoryResponseObject, error) {
	if h.accessReview == nil {
		return nil, errNotConfigured
	}
	bad := func(fe crud.FieldErrors) (gen.ListLoginHistoryResponseObject, error) {
		return gen.ListLoginHistory400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, nil, nil, loginSorts, "time")
	if qerr != nil {
		return bad(qerr)
	}
	from, to, err := accessreview.ValidateRange(req.Params.From, req.Params.To, time.Now())
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return bad(fe)
	}
	f := accessreview.EventFilter{From: from, To: to}
	if req.Params.UserId != nil {
		f.UserID = req.Params.UserId.String()
	}
	if req.Params.Outcome != nil {
		f.Outcome = string(*req.Params.Outcome)
	}
	network := false
	if a, ok := AccessFrom(ctx); ok {
		network = a.Effective.Can(loginNetworkPermission)
	}
	p, err := h.accessReview.ListEvents(ctx, actorFrom(ctx), q, f, network)
	if err != nil {
		return nil, err
	}
	out := gen.LoginEventPage{NetworkVisible: network, Items: make([]gen.LoginEvent, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, e := range p.Items {
		ev := gen.LoginEvent{Id: e.ID, OccurredAt: e.OccurredAt, Username: e.Username, DisplayName: e.DisplayName,
			Outcome: gen.LoginEventOutcome(e.Outcome), Method: gen.LoginEventMethod(e.Method), Client: gen.LoginEventClient(e.Client),
			Ip: e.IP, UserAgent: e.UserAgent}
		if e.UserID != nil {
			id := mustUUID(*e.UserID)
			ev.UserId = &id
		}
		if e.FailureReason != nil {
			r := gen.LoginEventFailureReason(*e.FailureReason)
			ev.FailureReason = &r
		}
		out.Items[i] = ev
	}
	return gen.ListLoginHistory200JSONResponse(out), nil
}

// ListAccessReview implements GET /access-review.
func (h *Handler) ListAccessReview(ctx context.Context, req gen.ListAccessReviewRequestObject) (gen.ListAccessReviewResponseObject, error) {
	if h.accessReview == nil {
		return nil, errNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, accessreview.SortKeys, accessreview.DefaultSort)
	if qerr != nil {
		return gen.ListAccessReview400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(qerr))}, nil
	}
	f := accessreview.ReviewFilter{DormantDays: accessreview.DefaultDormantDays}
	if d := req.Params.DormantDays; d != nil {
		if *d < 1 || *d > accessreview.MaxDormantDays {
			var fe crud.FieldErrors
			fe.Add("dormantDays", "invalid_days", "Dormant days must be between 1 and 3650.")
			return gen.ListAccessReview400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
		}
		f.DormantDays = *d
	}
	f.OnlyDormant = req.Params.Dormant != nil && *req.Params.Dormant
	f.OnlySensitive = req.Params.Sensitive != nil && *req.Params.Sensitive
	p, err := h.accessReview.List(ctx, actorFrom(ctx), q, f)
	if err != nil {
		return nil, err
	}
	out := gen.AccessReviewPage{Items: make([]gen.AccessReviewRow, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, r := range p.Items {
		row := gen.AccessReviewRow{UserId: mustUUID(r.UserID), Username: r.Username, DisplayName: r.DisplayName,
			Status: gen.AccessReviewRowStatus(r.Status), Roles: r.Roles, PermissionCount: r.PermissionCount,
			SensitivePermissions: r.SensitivePermissions, LastSignInAt: r.LastSignInAt, Dormant: r.Dormant, LastDecisionAt: r.LastDecisionAt}
		if r.LastDecision != nil {
			d := gen.AccessReviewRowLastDecision(*r.LastDecision)
			row.LastDecision = &d
		}
		out.Items[i] = row
	}
	return gen.ListAccessReview200JSONResponse(out), nil
}

// DecideAccessReview implements POST /access-review/{userId}/decisions.
func (h *Handler) DecideAccessReview(ctx context.Context, req gen.DecideAccessReviewRequestObject) (gen.DecideAccessReviewResponseObject, error) {
	if h.accessReview == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		var fe crud.FieldErrors
		fe.Add("decision", "required", "A decision is required.")
		return gen.DecideAccessReview400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	}
	d, err := h.accessReview.Decide(ctx, actorFrom(ctx), req.UserId.String(), string(req.Body.Decision), req.Body.Note)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.DecideAccessReview400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, accessreview.ErrNotFound):
		return gen.DecideAccessReview404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: parentLinkNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.DecideAccessReview201JSONResponse{Id: mustUUID(d.ID), UserId: mustUUID(d.UserID), Decision: gen.AccessReviewDecisionDecision(d.Decision),
		Note: d.Note, DecidedBy: mustUUID(d.DecidedBy), DecidedAt: d.DecidedAt}, nil
}
