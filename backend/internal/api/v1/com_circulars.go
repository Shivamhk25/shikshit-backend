package apiv1

import (
	"context"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/circulars"
)

// CircularActions are the operations of COM-06 beyond CRUD (circulars.Service satisfies it). The handlers use them when
// the configured circular service offers them.
type CircularActions interface {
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
