package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/sad/roletemplates"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// RoleTemplateService is what SAD-10 needs (roletemplates.Service satisfies it).
type RoleTemplateService interface {
	List(ctx context.Context) ([]roletemplates.Template, error)
	Get(ctx context.Context, code string) (roletemplates.Template, error)
	Create(ctx context.Context, a audit.Actor, in roletemplates.Input) (roletemplates.Template, error)
	Replace(ctx context.Context, a audit.Actor, code string, in roletemplates.Input) (roletemplates.Template, error)
	Delete(ctx context.Context, a audit.Actor, code string) error
}

// WithRoleTemplates enables the SAD-10 operations.
func WithRoleTemplates(s RoleTemplateService) Option { return func(h *Handler) { h.roleTemplates = s } }

func init() {
	for _, op := range []string{"ListRoleTemplates", "CreateRoleTemplate", "GetRoleTemplate", "ReplaceRoleTemplate", "DeleteRoleTemplate"} {
		platformOperations[op] = true
	}
}

func toGenRoleTemplate(t roletemplates.Template) gen.RoleTemplate {
	g := make([]gen.RoleTemplateGrant, len(t.Grants))
	for i, x := range t.Grants {
		g[i] = gen.RoleTemplateGrant{Permission: x.Permission, Scope: gen.RoleTemplateGrantScope(x.Scope)}
	}
	return gen.RoleTemplate{Code: t.Code, Name: t.Name, Description: t.Description, IsAdmin: t.IsAdmin, IsActive: t.IsActive,
		SortOrder: t.SortOrder, Grants: g, InstituteRoles: t.InstituteRoles}
}

func roleTemplateInput(code, name string, desc *string, active *bool, order *int, grants []gen.RoleTemplateGrant) roletemplates.Input {
	in := roletemplates.Input{Code: code, Name: name, Description: desc, IsActive: true, SortOrder: 100, Grants: make([]roletemplates.Grant, len(grants))}
	if active != nil {
		in.IsActive = *active
	}
	if order != nil {
		in.SortOrder = *order
	}
	for i, g := range grants {
		in.Grants[i] = roletemplates.Grant{Permission: g.Permission, Scope: string(g.Scope)}
	}
	return in
}

func roleTemplateConflict(err error) (gen.ConflictApplicationProblemPlusJSONResponse, bool) {
	code := ""
	switch {
	case errors.Is(err, roletemplates.ErrAdminTemplate):
		code = "admin_template"
	case errors.Is(err, roletemplates.ErrInUse):
		code = "in_use"
	default:
		return gen.ConflictApplicationProblemPlusJSONResponse{}, false
	}
	return gen.ConflictApplicationProblemPlusJSONResponse(problemBody(http.StatusConflict, code, err.Error())), true
}

// ListRoleTemplates implements GET /platform/role-templates.
func (h *Handler) ListRoleTemplates(ctx context.Context, _ gen.ListRoleTemplatesRequestObject) (gen.ListRoleTemplatesResponseObject, error) {
	if h.roleTemplates == nil {
		return nil, errNotConfigured
	}
	list, err := h.roleTemplates.List(ctx)
	if err != nil {
		return nil, err
	}
	out := gen.ListRoleTemplates200JSONResponse{Items: make([]gen.RoleTemplate, len(list))}
	for i, t := range list {
		out.Items[i] = toGenRoleTemplate(t)
	}
	return out, nil
}

// GetRoleTemplate implements GET /platform/role-templates/{code}.
func (h *Handler) GetRoleTemplate(ctx context.Context, req gen.GetRoleTemplateRequestObject) (gen.GetRoleTemplateResponseObject, error) {
	if h.roleTemplates == nil {
		return nil, errNotConfigured
	}
	t, err := h.roleTemplates.Get(ctx, req.Code)
	switch {
	case errors.Is(err, roletemplates.ErrNotFound):
		return gen.GetRoleTemplate404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: instituteNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetRoleTemplate200JSONResponse(toGenRoleTemplate(t)), nil
}

// CreateRoleTemplate implements POST /platform/role-templates.
func (h *Handler) CreateRoleTemplate(ctx context.Context, req gen.CreateRoleTemplateRequestObject) (gen.CreateRoleTemplateResponseObject, error) {
	if h.roleTemplates == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.CreateRoleTemplate400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "A request body is required.")}, nil
	}
	b := req.Body
	t, err := h.roleTemplates.Create(ctx, platformActor(ctx), roleTemplateInput(b.Code, b.Name, b.Description, b.IsActive, b.SortOrder, b.Grants))
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.CreateRoleTemplate400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badRequestFields(fe)}, nil
	case err != nil:
		return nil, err
	}
	return gen.CreateRoleTemplate201JSONResponse(toGenRoleTemplate(t)), nil
}

// ReplaceRoleTemplate implements PUT /platform/role-templates/{code}.
func (h *Handler) ReplaceRoleTemplate(ctx context.Context, req gen.ReplaceRoleTemplateRequestObject) (gen.ReplaceRoleTemplateResponseObject, error) {
	if h.roleTemplates == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.ReplaceRoleTemplate400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "A request body is required.")}, nil
	}
	b := req.Body
	t, err := h.roleTemplates.Replace(ctx, platformActor(ctx), req.Code, roleTemplateInput(req.Code, b.Name, b.Description, b.IsActive, b.SortOrder, b.Grants))
	var fe crud.FieldErrors
	switch {
	case errors.Is(err, roletemplates.ErrNotFound):
		return gen.ReplaceRoleTemplate404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: instituteNotFound()}, nil
	case errors.As(err, &fe):
		return gen.ReplaceRoleTemplate400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badRequestFields(fe)}, nil
	case err != nil:
		if c, ok := roleTemplateConflict(err); ok {
			return gen.ReplaceRoleTemplate409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: c}, nil
		}
		return nil, err
	}
	return gen.ReplaceRoleTemplate200JSONResponse(toGenRoleTemplate(t)), nil
}

// DeleteRoleTemplate implements DELETE /platform/role-templates/{code}.
func (h *Handler) DeleteRoleTemplate(ctx context.Context, req gen.DeleteRoleTemplateRequestObject) (gen.DeleteRoleTemplateResponseObject, error) {
	if h.roleTemplates == nil {
		return nil, errNotConfigured
	}
	err := h.roleTemplates.Delete(ctx, platformActor(ctx), req.Code)
	switch {
	case errors.Is(err, roletemplates.ErrNotFound):
		return gen.DeleteRoleTemplate404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: instituteNotFound()}, nil
	case err != nil:
		if c, ok := roleTemplateConflict(err); ok {
			return gen.DeleteRoleTemplate409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: c}, nil
		}
		return nil, err
	}
	return gen.DeleteRoleTemplate204Response{}, nil
}
