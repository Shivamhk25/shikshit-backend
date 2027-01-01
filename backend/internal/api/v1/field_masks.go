package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/iam/fieldmasks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/addresses"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// FieldMaskService is what the field-mask operations need (fieldmasks.Service satisfies it).
type FieldMaskService interface {
	List(ctx context.Context, roleID string) ([]fieldmasks.Item, error)
	Replace(ctx context.Context, a audit.Actor, roleID string, in []fieldmasks.Setting) ([]fieldmasks.Item, error)
}

// WithFieldMasks enables the /roles/{roleId}/field-masks operations.
func WithFieldMasks(s FieldMaskService) Option { return func(h *Handler) { h.fieldMasks = s } }

func toGenFieldMasks(in []fieldmasks.Item) []gen.FieldMaskSetting {
	out := make([]gen.FieldMaskSetting, len(in))
	for i, x := range in {
		out[i] = gen.FieldMaskSetting{Resource: x.Resource, Field: x.Field, Label: x.Label, DefaultVisible: x.DefaultVisible, Visible: x.Visible, Overridden: x.Overridden}
	}
	return out
}

// ListRoleFieldMasks implements GET /roles/{roleId}/field-masks.
func (h *Handler) ListRoleFieldMasks(ctx context.Context, req gen.ListRoleFieldMasksRequestObject) (gen.ListRoleFieldMasksResponseObject, error) {
	if h.fieldMasks == nil {
		return nil, errNotConfigured
	}
	items, err := h.fieldMasks.List(ctx, req.RoleId.String())
	if errors.Is(err, fieldmasks.ErrNotFound) {
		return gen.ListRoleFieldMasks404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(roleNotFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.ListRoleFieldMasks200JSONResponse{Items: toGenFieldMasks(items)}, nil
}

// ReplaceRoleFieldMasks implements PUT /roles/{roleId}/field-masks.
func (h *Handler) ReplaceRoleFieldMasks(ctx context.Context, req gen.ReplaceRoleFieldMasksRequestObject) (gen.ReplaceRoleFieldMasksResponseObject, error) {
	if h.fieldMasks == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.ReplaceRoleFieldMasks400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required."))}, nil
	}
	in := make([]fieldmasks.Setting, len(req.Body.Items))
	for i, x := range req.Body.Items {
		in[i] = fieldmasks.Setting{Resource: x.Resource, Field: x.Field, Visible: x.Visible}
	}
	items, err := h.fieldMasks.Replace(ctx, actorFrom(ctx), req.RoleId.String(), in)
	var fe crud.FieldErrors
	switch {
	case errors.Is(err, fieldmasks.ErrNotFound):
		return gen.ReplaceRoleFieldMasks404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(roleNotFound())}, nil
	case errors.As(err, &fe):
		return gen.ReplaceRoleFieldMasks400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case err != nil:
		return nil, err
	}
	return gen.ReplaceRoleFieldMasks200JSONResponse{Items: toGenFieldMasks(items)}, nil
}

// maskedAddresses withholds the street lines and postcode from callers whose roles do not show them (IAM-07). The
// mask comes from the caller's access on the request; without one the service refuses, it never shows.
type maskedAddresses struct{ StudentAddressService }

// maskedAddress empties what the caller must not see. Line 1 is a required field in the contract, so it is "".
func maskedAddress(ctx context.Context, a addresses.Address) addresses.Address {
	acc, ok := AccessFrom(ctx)
	if ok && !acc.Effective.Masked("stu.student_addresses", "street_address") {
		return a
	}
	a.Line1, a.Line2, a.Postcode = "", nil, nil
	return a
}

func (m maskedAddresses) ListAudited(ctx context.Context, actor audit.Actor, q crud.ListQuery, f addresses.Filter) (crud.Page[addresses.Address], error) {
	p, err := m.StudentAddressService.ListAudited(ctx, actor, q, f)
	for i := range p.Items {
		p.Items[i] = maskedAddress(ctx, p.Items[i])
	}
	return p, err
}

func (m maskedAddresses) View(ctx context.Context, actor audit.Actor, id string) (addresses.Address, error) {
	a, err := m.StudentAddressService.View(ctx, actor, id)
	return maskedAddress(ctx, a), err
}

func (m maskedAddresses) Create(ctx context.Context, actor audit.Actor, in addresses.Input) (addresses.Address, error) {
	a, err := m.StudentAddressService.Create(ctx, actor, in)
	return maskedAddress(ctx, a), err
}

func (m maskedAddresses) Update(ctx context.Context, actor audit.Actor, id string, in addresses.Input) (addresses.Address, error) {
	a, err := m.StudentAddressService.Update(ctx, actor, id, in)
	return maskedAddress(ctx, a), err
}
