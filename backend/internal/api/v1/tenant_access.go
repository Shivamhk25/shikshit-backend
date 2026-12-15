package apiv1

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/identity"
)

// InstituteSwitcher is multi-institute access (IAM-08). The identity service implements it next to Authenticator.
type InstituteSwitcher interface {
	MyInstitutes(ctx context.Context, userID string) (identity.Institute, []identity.Institute, error)
	SwitchInstitute(ctx context.Context, actor audit.Actor, userID, code string, c identity.Client) (identity.Institute, identity.Tokens, error)
}

func (h *Handler) switcher(ctx context.Context) (InstituteSwitcher, identity.Principal, error) {
	m, ok := h.auth.(InstituteSwitcher)
	p, pok := PrincipalFrom(ctx)
	if !ok || !pok || p.Support != nil {
		return nil, p, errAuthNotConfigured
	}
	return m, p, nil
}

func toInstituteRef(i identity.Institute) gen.InstituteRef {
	return gen.InstituteRef{Code: i.Code, Name: i.Name}
}

// ListMyInstitutes implements GET /me/institutes.
func (h *Handler) ListMyInstitutes(ctx context.Context, _ gen.ListMyInstitutesRequestObject) (gen.ListMyInstitutesResponseObject, error) {
	m, p, err := h.switcher(ctx)
	if err != nil {
		return nil, err
	}
	cur, items, err := m.MyInstitutes(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	out := gen.ListMyInstitutes200JSONResponse{Current: toInstituteRef(cur), Items: make([]gen.InstituteRef, 0, len(items))}
	for _, i := range items {
		out.Items = append(out.Items, toInstituteRef(i))
	}
	return out, nil
}

// SwitchInstitute implements POST /me/institutes/switch.
func (h *Handler) SwitchInstitute(ctx context.Context, req gen.SwitchInstituteRequestObject) (gen.SwitchInstituteResponseObject, error) {
	m, p, err := h.switcher(ctx)
	if err != nil {
		return nil, err
	}
	code := ""
	if req.Body != nil {
		code = strings.TrimSpace(req.Body.Institute)
	}
	if len(code) < 2 || len(code) > 63 {
		return gen.SwitchInstitute400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
			problemBody(http.StatusBadRequest, "validation_failed", "institute is required"))}, nil
	}
	var clientName *string
	if mt := metaFrom(ctx); mt != nil && mt.client != "" {
		clientName = &mt.client
	}
	inst, tokens, err := m.SwitchInstitute(ctx, actorFrom(ctx), p.UserID, code, clientFrom(ctx, clientName, nil))
	switch {
	case err == nil:
		// The refresh token goes in the body, never a cookie: a cookie would be set for this institute's host.
		rt := tokens.RefreshToken
		return gen.SwitchInstitute200JSONResponse{Institute: toInstituteRef(inst), Tokens: toTokenResponse(tokens, &rt)}, nil
	case errors.Is(err, identity.ErrNotLinked):
		return gen.SwitchInstitute403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
			problemBody(http.StatusForbidden, "institute_not_linked", "Your account is not linked to that institute."))}, nil
	case errors.Is(err, identity.ErrInstituteUnavailable):
		return gen.SwitchInstitute403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
			problemBody(http.StatusForbidden, "institute_unavailable", "That institute is not available to you right now."))}, nil
	case errors.Is(err, identity.ErrSignInRequired):
		return gen.SwitchInstitute409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problemBody(http.StatusConflict, "sign_in_required", "Sign in to that institute directly."))}, nil
	default:
		return nil, err
	}
}
