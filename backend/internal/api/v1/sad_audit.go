package apiv1

import (
	"context"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/sad/auditlog"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// PlatformAuditService is what SAD-07 needs (auditlog.Service satisfies it).
type PlatformAuditService interface {
	Events(ctx context.Context, q auditlog.Query) (auditlog.Page[auditlog.Event], error)
	DataAccess(ctx context.Context, a audit.Actor, q auditlog.Query) (auditlog.Page[auditlog.Access], error)
}

// WithPlatformAudit enables the SAD-07 operations.
func WithPlatformAudit(s PlatformAuditService) Option {
	return func(h *Handler) { h.platformAudit = s }
}

func init() {
	platformOperations["ListPlatformAuditEvents"] = true
	platformOperations["ListPlatformDataAccess"] = true
}

func uuidStr(u *openapi_types.UUID) string {
	if u == nil {
		return ""
	}
	return u.String()
}

func nextCursor(c string) *string {
	if c == "" {
		return nil
	}
	return &c
}

// ListPlatformAuditEvents implements GET /platform/audit/events.
func (h *Handler) ListPlatformAuditEvents(ctx context.Context, req gen.ListPlatformAuditEventsRequestObject) (gen.ListPlatformAuditEventsResponseObject, error) {
	if h.platformAudit == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q := auditlog.Query{From: p.From, To: p.To, InstituteID: uuidStr(p.InstituteId), ActorID: uuidStr(p.ActorId)}
	if p.ResourceType != nil {
		q.ResourceType = *p.ResourceType
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	if p.Cursor != nil {
		q.Cursor = *p.Cursor
	}
	if p.ActorType != nil {
		q.ActorType = string(*p.ActorType)
	}
	if p.Action != nil {
		q.Action = *p.Action
	}
	page, err := h.platformAudit.Events(ctx, q)
	if fe, ok := err.(crud.FieldErrors); ok {
		return gen.ListPlatformAuditEvents400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badRequestFields(fe)}, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.ListPlatformAuditEvents200JSONResponse{Items: make([]gen.PlatformAuditEvent, len(page.Items)), NextCursor: nextCursor(page.NextCursor)}
	for i, e := range page.Items {
		out.Items[i] = gen.PlatformAuditEvent{Id: e.ID, InstituteId: optUUID(e.InstituteID), OccurredAt: e.OccurredAt, ActorType: e.ActorType, ActorId: optUUID(e.ActorID),
			Source: e.Source, Action: e.Action, ResourceType: e.ResourceType, ResourceId: e.ResourceID, RequestId: e.RequestID}
	}
	return out, nil
}

// ListPlatformDataAccess implements GET /platform/audit/data-access.
func (h *Handler) ListPlatformDataAccess(ctx context.Context, req gen.ListPlatformDataAccessRequestObject) (gen.ListPlatformDataAccessResponseObject, error) {
	if h.platformAudit == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q := auditlog.Query{From: p.From, To: p.To, InstituteID: uuidStr(p.InstituteId), ActorID: uuidStr(p.UserId)}
	if p.ResourceType != nil {
		q.ResourceType = *p.ResourceType
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	if p.Cursor != nil {
		q.Cursor = *p.Cursor
	}
	page, err := h.platformAudit.DataAccess(ctx, platformActor(ctx), q)
	if fe, ok := err.(crud.FieldErrors); ok {
		return gen.ListPlatformDataAccess400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badRequestFields(fe)}, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.ListPlatformDataAccess200JSONResponse{Items: make([]gen.PlatformDataAccess, len(page.Items)), NextCursor: nextCursor(page.NextCursor)}
	for i, e := range page.Items {
		out.Items[i] = gen.PlatformDataAccess{Id: e.ID, InstituteId: mustUUID(e.InstituteID), OccurredAt: e.OccurredAt, UserId: mustUUID(e.UserID), ResourceType: e.ResourceType,
			ResourceId: e.ResourceID, Fields: e.Fields, Purpose: e.Purpose, RequestId: e.RequestID}
	}
	return out, nil
}
