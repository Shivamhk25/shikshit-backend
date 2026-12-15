package apiv1

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fnd/search"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// SearchService is what GET /search needs (search.Service satisfies it).
type SearchService interface {
	Search(ctx context.Context, a audit.Actor, q string, limit int, allowed []search.Source) ([]search.Group, error)
}

// WithSearch enables GET /search (FND-22). Without it the operation answers 501.
func WithSearch(s SearchService) Option { return func(h *Handler) { h.search = s } }

// searchTypes says which list operation each searchable type follows and which screen opens its hits. The permission,
// module and data scope are read from operationAccess and scopedResources for that operation, so search cannot grant
// more than the type's own list endpoint does.
var searchTypes = []struct {
	typ      search.Type
	listOp   string
	screenID string
}{
	{search.Student, "ListStudents", "students"},
	{search.Guardian, "ListGuardians", "guardians"},
	{search.Class, "ListSchoolClasses", "classes"},
	{search.Staff, "ListUsers", "users"},
}

// Search implements GET /search. The operation needs no single permission (it spans modules); each type is checked
// here with the module, permission and scope of its list endpoint, and a type the caller may not see is left out.
func (h *Handler) Search(ctx context.Context, req gen.SearchRequestObject) (gen.SearchResponseObject, error) {
	if h.search == nil {
		return nil, errNotConfigured
	}
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return nil, errAuthNotConfigured
	}
	var fe crud.FieldErrors
	q, err := search.Validate(req.Params.Q)
	if errors.As(err, &fe) {
		return badSearch(fe), nil
	}
	want := map[search.Type]bool{}
	if req.Params.Types != nil {
		for _, t := range *req.Params.Types {
			if !slices.Contains([]string{"screen", "student", "guardian", "class", "staff"}, string(t)) {
				fe.Add("types", "invalid", "Unknown type "+string(t)+".")
			}
			want[search.Type(t)] = true
		}
	}
	limit := 0
	if req.Params.Limit != nil {
		if limit = *req.Params.Limit; limit < 1 || limit > search.MaxLimit {
			fe.Add("limit", "invalid", "The limit is 1 to 10.")
		}
	}
	if len(fe) > 0 {
		return badSearch(fe), nil
	}
	all := len(want) == 0
	a, err := h.resolveFor(ctx, p)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = search.DefaultLimit
	}
	var allowed []search.Source
	for _, st := range searchTypes {
		need := operationAccess[st.listOp]
		if !(all || want[st.typ]) || !contains(a.Modules, need.Module) || !a.Effective.Can(need.Permission) {
			continue
		}
		if sctx, ok := scopedContext(ctx, a, need.Permission); ok {
			allowed = append(allowed, search.Source{Type: st.typ, Ctx: sctx})
		}
	}
	found, err := h.search.Search(ctx, actorFrom(ctx), q, limit, allowed)
	if err != nil {
		return nil, err
	}
	inMenu := map[string]bool{}
	for _, s := range a.Screens {
		inMenu[s.ID] = true
	}
	out := gen.SearchResults{Groups: []gen.SearchGroup{}}
	if all || want[search.Screen] {
		var hits []gen.SearchHit
		needle := strings.ToLower(q)
		for _, s := range a.Screens {
			if len(hits) < limit && strings.Contains(strings.ToLower(s.Label), needle) {
				id := s.ID
				hits = append(hits, gen.SearchHit{Id: id, Title: s.Label, ScreenId: &id})
			}
		}
		if len(hits) > 0 {
			out.Groups = append(out.Groups, gen.SearchGroup{Type: gen.SearchTypeScreen, Items: hits})
		}
	}
	for _, g := range found {
		var screen *string
		for _, st := range searchTypes {
			if st.typ == g.Type && inMenu[st.screenID] {
				id := st.screenID
				screen = &id
			}
		}
		items := make([]gen.SearchHit, len(g.Hits))
		for i, h := range g.Hits {
			items[i] = gen.SearchHit{Id: h.ID, Title: h.Title, ScreenId: screen}
			if h.Subtitle != "" {
				sub := h.Subtitle
				items[i].Subtitle = &sub
			}
		}
		out.Groups = append(out.Groups, gen.SearchGroup{Type: gen.SearchType(g.Type), Items: items})
	}
	return gen.Search200JSONResponse(out), nil
}

func badSearch(fe crud.FieldErrors) gen.Search400ApplicationProblemPlusJSONResponse {
	return gen.Search400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}
}
