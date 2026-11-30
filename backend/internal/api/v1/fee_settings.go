package apiv1

import (
	"context"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/studentfeeelections"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// FeeSettingsService reads and changes a school's fee settings (studentfeeelections.Service satisfies it).
type FeeSettingsService interface {
	Settings(ctx context.Context) (studentfeeelections.Settings, error)
	SetScope(ctx context.Context, a audit.Actor, scope string) (studentfeeelections.Settings, error)
}

// WithFeeSettings enables /fee-settings.
func WithFeeSettings(s FeeSettingsService) Option {
	return func(h *Handler) { h.feeSettings = s }
}

func init() {
	operationAccess["GetFeeSettings"] = struct{ Permission, Module string }{"fee.student_fee_elections.view", "fee"}
	operationAccess["SetFeeSettings"] = struct{ Permission, Module string }{"iam.institute_settings.manage", "fee"}
}

func (f feeFail) VisitGetFeeSettingsResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitSetFeeSettingsResponse(w http.ResponseWriter) error { return f.write(w) }

func genFeeSettings(s studentfeeelections.Settings) gen.FeeSettings {
	return gen.FeeSettings{ElectionScope: gen.FeeSettingsElectionScope(s.ElectionScope), Locked: s.Locked}
}

// GetFeeSettings implements GET /fee-settings.
func (h *Handler) GetFeeSettings(ctx context.Context, _ gen.GetFeeSettingsRequestObject) (gen.GetFeeSettingsResponseObject, error) {
	if h.feeSettings == nil {
		return nil, errNotConfigured
	}
	s, err := h.feeSettings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetFeeSettings200JSONResponse(genFeeSettings(s)), nil
}

// SetFeeSettings implements PUT /fee-settings.
func (h *Handler) SetFeeSettings(ctx context.Context, req gen.SetFeeSettingsRequestObject) (gen.SetFeeSettingsResponseObject, error) {
	if h.feeSettings == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return feeFail(validationProblem(crud.FieldErrors{{Field: "electionScope", Code: "required", Message: "Choose year or schedule."}})), nil
	}
	s, err := h.feeSettings.SetScope(ctx, actorFrom(ctx), string(req.Body.ElectionScope))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SetFeeSettings200JSONResponse(genFeeSettings(s)), nil
}
