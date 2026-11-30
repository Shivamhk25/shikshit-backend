package apiv1

import (
	"context"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/crt/placeholders"
)

func genPlaceholders(ps []placeholders.Placeholder) []gen.TemplatePlaceholder {
	out := make([]gen.TemplatePlaceholder, len(ps))
	for i, p := range ps {
		out[i] = gen.TemplatePlaceholder{Name: p.Name, Label: p.Label, Example: p.Example}
	}
	return out
}

// ListCertificatePlaceholders implements GET /certificate-templates/placeholders (CRT-03). The list is the same for
// every school, so it needs no database.
func (h *Handler) ListCertificatePlaceholders(_ context.Context, _ gen.ListCertificatePlaceholdersRequestObject) (gen.ListCertificatePlaceholdersResponseObject, error) {
	return gen.ListCertificatePlaceholders200JSONResponse{Items: genPlaceholders(placeholders.Certificate)}, nil
}

// ListPrintTemplateTokens implements GET /print-templates/tokens/{kind} (CRT-05). An unknown kind is 404.
func (h *Handler) ListPrintTemplateTokens(_ context.Context, req gen.ListPrintTemplateTokensRequestObject) (gen.ListPrintTemplateTokensResponseObject, error) {
	tokens, ok := placeholders.Tokens[req.Kind]
	if !ok {
		return gen.ListPrintTemplateTokens404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
			problemBody(http.StatusNotFound, "not_found", "No such document kind."))}, nil
	}
	return gen.ListPrintTemplateTokens200JSONResponse{DocumentKind: gen.PrintTemplateTokensDocumentKind(req.Kind), Items: genPlaceholders(tokens)}, nil
}
