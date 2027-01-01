package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/instantmessages"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// InstantMessageActions are the operations of COM-04 beyond CRUD (instantmessages.Service satisfies it). The handlers use them when
// the configured instant message service offers them.
type InstantMessageActions interface {
	Publish(ctx context.Context, actor audit.Actor, id string) (instantmessages.Item, error)
	Channels() []instantmessages.Channel
	GetMine(ctx context.Context, actor audit.Actor, id string) (instantmessages.Mine, error)
}

// ListInstantMessageChannels implements GET /instant-messages/channels.
func (h *Handler) ListInstantMessageChannels(_ context.Context, _ gen.ListInstantMessageChannelsRequestObject) (gen.ListInstantMessageChannelsResponseObject, error) {
	c, ok := h.instantMessages.(InstantMessageActions)
	if !ok {
		return nil, errNotConfigured
	}
	chs := c.Channels()
	out := gen.ListInstantMessageChannels200JSONResponse{Items: make([]gen.InstantMessageChannel, len(chs))}
	for i, ch := range chs {
		out.Items[i] = gen.InstantMessageChannel{Code: gen.InstantMessageChannelCode(ch.Code), Label: ch.Label, Available: ch.Available}
	}
	return out, nil
}

// PublishInstantMessage implements POST /instant-messages/{messageId}/publish.
func (h *Handler) PublishInstantMessage(ctx context.Context, req gen.PublishInstantMessageRequestObject) (gen.PublishInstantMessageResponseObject, error) {
	c, ok := h.instantMessages.(InstantMessageActions)
	if !ok {
		return nil, errNotConfigured
	}
	it, err := c.Publish(ctx, actorFrom(ctx), req.MessageId.String())
	var conflict resource.ConflictError
	switch {
	case errors.As(err, &conflict):
		return gen.PublishInstantMessage409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problemBody(http.StatusConflict, conflict.Code, conflict.Message))}, nil
	case errors.Is(err, resource.ErrNotFound):
		return gen.PublishInstantMessage404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
			problemBody(http.StatusNotFound, "not_found", ""))}, nil
	case err != nil:
		return nil, err
	}
	return gen.PublishInstantMessage200JSONResponse(toGenInstantMessage(it)), nil
}

// GetMyInstantMessage implements GET /me/instant-messages/{messageId}.
func (h *Handler) GetMyInstantMessage(ctx context.Context, req gen.GetMyInstantMessageRequestObject) (gen.GetMyInstantMessageResponseObject, error) {
	c, ok := h.instantMessages.(InstantMessageActions)
	if !ok {
		return nil, errNotConfigured
	}
	m, err := c.GetMine(ctx, actorFrom(ctx), req.MessageId)
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return gen.GetMyInstantMessage404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
			problemBody(http.StatusNotFound, "not_found", ""))}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetMyInstantMessage200JSONResponse{Id: mustUUID(m.ID), Title: m.Title, Body: m.Body, SentAt: m.SentAt, ReadAt: m.ReadAt}, nil
}
