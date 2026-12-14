package apiv1

import (
	"context"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/crt/reportcardtemplates"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// ReportCardTemplateCopier is the copy action of CRT-04 (reportcardtemplates.Service satisfies it). The handler uses
// it when the configured report card template service offers it.
type ReportCardTemplateCopier interface {
	Copy(ctx context.Context, actor audit.Actor, id, code string, title *string) (reportcardtemplates.Template, error)
}

// ListReportCardSignatureOptions implements GET /report-card-templates/signature-options (CRT-04). The list is fixed
// in code, the same for every school.
func (h *Handler) ListReportCardSignatureOptions(_ context.Context, _ gen.ListReportCardSignatureOptionsRequestObject) (gen.ListReportCardSignatureOptionsResponseObject, error) {
	out := gen.ListReportCardSignatureOptions200JSONResponse{Items: make([]gen.ReportCardSignatureOption, len(reportcardtemplates.Signatories))}
	for i, s := range reportcardtemplates.Signatories {
		out.Items[i] = gen.ReportCardSignatureOption{Code: s.Code, Label: s.Label}
	}
	return out, nil
}

// CopyReportCardTemplate implements POST /report-card-templates/{templateId}/copy (CRT-04).
func (h *Handler) CopyReportCardTemplate(ctx context.Context, req gen.CopyReportCardTemplateRequestObject) (gen.CopyReportCardTemplateResponseObject, error) {
	c, ok := h.reportCardTemplates.(ReportCardTemplateCopier)
	if !ok {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.CopyReportCardTemplate400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
			problemBody(http.StatusBadRequest, "validation_failed", "A request body is required."))}, nil
	}
	it, err := c.Copy(ctx, actorFrom(ctx), req.TemplateId.String(), req.Body.Code, req.Body.Title)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.CopyReportCardTemplate400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, resource.ErrNotFound):
		return gen.CopyReportCardTemplate404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
			problemBody(http.StatusNotFound, "not_found", ""))}, nil
	case err != nil:
		return nil, err
	}
	return gen.CopyReportCardTemplate201JSONResponse(toGenReportCardTemplate(it)), nil
}

// Array conversions used by the generated maps (kinds uuid[] and string[] of scripts/resource_dsl.py). Responses
// always carry an array, never null.

func uuidsOf(ids []string) []openapi_types.UUID {
	out := make([]openapi_types.UUID, len(ids))
	for i, id := range ids {
		out[i] = mustUUID(id)
	}
	return out
}

func uuidStrsOf(p *[]openapi_types.UUID) []string {
	if p == nil {
		return nil
	}
	out := make([]string, len(*p))
	for i, u := range *p {
		out[i] = u.String()
	}
	return out
}

func strList(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

func strListOf(p *[]string) []string {
	if p == nil {
		return nil
	}
	return *p
}
