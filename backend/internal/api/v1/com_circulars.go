package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/circulars"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// CircularActions are the operations of COM-06 beyond CRUD (circulars.Service satisfies it). The handlers use them when
// the configured circular service offers them.
type CircularActions interface {
	Publish(ctx context.Context, actor audit.Actor, id string) (circulars.Item, error)
	Channels() []circulars.Channel
}

// ListCircularChannels implements GET /circulars/channels.
func (h *Handler) ListCircularChannels(_ context.Context, _ gen.ListCircularChannelsRequestObject) (gen.ListCircularChannelsResponseObject, error) {
	c, ok := h.circulars.(CircularActions)
	if !ok {
		return nil, errNotConfigured
	}
	chs := c.Channels()
	out := gen.ListCircularChannels200JSONResponse{Items: make([]gen.CircularChannel, len(chs))}
	for i, ch := range chs {
		out.Items[i] = gen.CircularChannel{Code: gen.CircularChannelCode(ch.Code), Label: ch.Label, Available: ch.Available}
	}
	return out, nil
}

// PublishCircular implements POST /circulars/{circularId}/publish.
func (h *Handler) PublishCircular(ctx context.Context, req gen.PublishCircularRequestObject) (gen.PublishCircularResponseObject, error) {
	c, ok := h.circulars.(CircularActions)
	if !ok {
		return nil, errNotConfigured
	}
	it, err := c.Publish(ctx, actorFrom(ctx), req.CircularId.String())
	var conflict resource.ConflictError
	switch {
	case errors.As(err, &conflict):
		return gen.PublishCircular409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problemBody(http.StatusConflict, conflict.Code, conflict.Message))}, nil
	case errors.Is(err, resource.ErrNotFound):
		return gen.PublishCircular404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
			problemBody(http.StatusNotFound, "not_found", ""))}, nil
	case err != nil:
		return nil, err
	}
	return gen.PublishCircular200JSONResponse(toGenCircular(it)), nil
}
