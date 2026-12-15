package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/delegations"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// AccessDelegationService is what the temporary-access operations need (delegations.Service satisfies it).
type AccessDelegationService interface {
	List(ctx context.Context, f delegations.Filter) ([]delegations.Delegation, error)
	Create(ctx context.Context, a audit.Actor, caller authz.Effective, in delegations.Input) (delegations.Delegation, error)
	Revoke(ctx context.Context, a audit.Actor, id string) error
}

// WithAccessDelegations enables the /access-delegations operations.
func WithAccessDelegations(s AccessDelegationService) Option {
	return func(h *Handler) { h.accessDelegations = s }
}

func toGenAccessDelegation(x delegations.Delegation) gen.AccessDelegation {
	return gen.AccessDelegation{
		Id: mustUUID(x.ID), GranteeId: mustUUID(x.GranteeID), GranteeName: x.GranteeName, RoleId: mustUUID(x.RoleID), RoleName: x.RoleName,
		GrantorId: mustUUID(x.GrantorID), GrantorName: x.GrantorName, StartsAt: x.StartsAt, EndsAt: x.EndsAt, Reason: x.Reason,
		Status: gen.AccessDelegationStatus(x.Status), RevokedAt: x.RevokedAt, CreatedAt: x.CreatedAt,
	}
}

// ListAccessDelegations implements GET /access-delegations.
func (h *Handler) ListAccessDelegations(ctx context.Context, req gen.ListAccessDelegationsRequestObject) (gen.ListAccessDelegationsResponseObject, error) {
	if h.accessDelegations == nil {
		return nil, errNotConfigured
	}
	f := delegations.Filter{GranteeID: uuidOr(req.Params.GranteeId)}
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
	}
	list, err := h.accessDelegations.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := gen.ListAccessDelegations200JSONResponse{Items: make([]gen.AccessDelegation, len(list))}
	for i, x := range list {
		out.Items[i] = toGenAccessDelegation(x)
	}
	return out, nil
}

// CreateAccessDelegation implements POST /access-delegations. The caller's own access, without any delegation,
// bounds what can be lent.
func (h *Handler) CreateAccessDelegation(ctx context.Context, req gen.CreateAccessDelegationRequestObject) (gen.CreateAccessDelegationResponseObject, error) {
	if h.accessDelegations == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.CreateAccessDelegation400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required."))}, nil
	}
	acc, ok := AccessFrom(ctx)
	if !ok {
		return nil, errAuthNotConfigured
	}
	b := req.Body
	x, err := h.accessDelegations.Create(ctx, actorFrom(ctx), acc.Base, delegations.Input{
		GranteeID: b.GranteeId.String(), RoleID: b.RoleId.String(), StartsAt: b.StartsAt, EndsAt: b.EndsAt, Reason: b.Reason})
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return gen.CreateAccessDelegation400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	}
	if p, ok := cannotGrant(err); ok {
		return gen.CreateAccessDelegation403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(p)}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateAccessDelegation201JSONResponse(toGenAccessDelegation(x)), nil
}

// RevokeAccessDelegation implements DELETE /access-delegations/{delegationId}.
func (h *Handler) RevokeAccessDelegation(ctx context.Context, req gen.RevokeAccessDelegationRequestObject) (gen.RevokeAccessDelegationResponseObject, error) {
	if h.accessDelegations == nil {
		return nil, errNotConfigured
	}
	err := h.accessDelegations.Revoke(ctx, actorFrom(ctx), req.DelegationId.String())
	if errors.Is(err, delegations.ErrNotFound) {
		return gen.RevokeAccessDelegation404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(problemBody(http.StatusNotFound, "not_found", ""))}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.RevokeAccessDelegation204Response{}, nil
}
