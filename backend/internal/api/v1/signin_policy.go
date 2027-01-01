package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authpolicy"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// SignInPolicyService is the subset of signin.Service used by the handler (IAM-10).
type SignInPolicyService interface {
	Get(ctx context.Context) (authpolicy.Policy, error)
	Set(ctx context.Context, a audit.Actor, in authpolicy.Policy) (authpolicy.Policy, error)
}

// WithSignInPolicy enables the sign-in policy operations. Without it they answer 501.
func WithSignInPolicy(s SignInPolicyService) Option { return func(h *Handler) { h.signInPolicy = s } }

func toGenSignInPolicy(p authpolicy.Policy) gen.SignInPolicy {
	return gen.SignInPolicy{PasswordLogin: p.PasswordLogin, GoogleLogin: p.GoogleLogin, GoogleDomains: p.GoogleDomains,
		MfaRequiredRoles: p.MFARequiredRoles, SessionDays: p.SessionDays, IdleTimeoutMinutes: p.IdleTimeoutMinutes,
		MaxFailedLogins: p.MaxFailedLogins, LockMinutes: p.LockMinutes}
}

// GetSignInPolicy implements GET /institute/sign-in-policy.
func (h *Handler) GetSignInPolicy(ctx context.Context, _ gen.GetSignInPolicyRequestObject) (gen.GetSignInPolicyResponseObject, error) {
	if h.signInPolicy == nil {
		return nil, errNotConfigured
	}
	p, err := h.signInPolicy.Get(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetSignInPolicy200JSONResponse(toGenSignInPolicy(p)), nil
}

// SetSignInPolicy implements PUT /institute/sign-in-policy.
func (h *Handler) SetSignInPolicy(ctx context.Context, req gen.SetSignInPolicyRequestObject) (gen.SetSignInPolicyResponseObject, error) {
	if h.signInPolicy == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.SetSignInPolicy400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required."))}, nil
	}
	b := req.Body
	p, err := h.signInPolicy.Set(ctx, actorFrom(ctx), authpolicy.Policy{PasswordLogin: b.PasswordLogin, GoogleLogin: b.GoogleLogin,
		GoogleDomains: b.GoogleDomains, MFARequiredRoles: b.MfaRequiredRoles, SessionDays: b.SessionDays,
		IdleTimeoutMinutes: b.IdleTimeoutMinutes, MaxFailedLogins: b.MaxFailedLogins, LockMinutes: b.LockMinutes})
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.SetSignInPolicy400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case err != nil:
		return nil, err
	}
	return gen.SetSignInPolicy200JSONResponse(toGenSignInPolicy(p)), nil
}
