// Package instantmessages implements COM-04 Instant Messages: short messages to the whole school, some roles, or some
// class sections, now or later. The rules and the delivery are in package broadcast (shared with circulars); this
// package names its tables and permissions.
package instantmessages

import (
	"context"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/broadcast"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/jobs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/messaging"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Types used by the generated API layer.
type (
	Item    = broadcast.Item
	Input   = broadcast.Input
	Filter  = broadcast.Filter
	Channel = broadcast.Channel
	Mine    = broadcast.Mine
)

// ErrNotFound is returned when the message does not exist in this institute or is outside the caller's class sections.
var ErrNotFound = resource.ErrNotFound

// SortKeys and DefaultSort are the list sort rules.
var (
	SortKeys    = broadcast.SortKeys
	DefaultSort = broadcast.DefaultSort
)

// JobSend is the job kind of a scheduled instant message.
const JobSend = "com.instant_message.send"

var kind = broadcast.Kind{
	Table: "instant_messages", RecipientTable: "instant_message_recipients",
	Action: "instant_messages", ResourceType: "instant_message", NotifyKind: "com.instant_message", Job: JobSend, Path: "/instant-messages",
	TitleOptional: true, FallbackTitle: "New message", BodyMax: 1000,
}

// Service is the instant messages service. Mail is nil when no mail server is configured (the email channel is then refused).
type Service struct {
	DB   tenancy.Beginner
	Mail *messaging.Outbox
	Now  func() time.Time
}

func (s Service) svc() broadcast.Service {
	return broadcast.Service{Kind: kind, DB: s.DB, Mail: s.Mail, Now: s.Now}
}

// List returns one page of instant messages.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Item], error) {
	return s.svc().List(ctx, q, f)
}

// Get returns one message.
func (s Service) Get(ctx context.Context, id string) (Item, error) { return s.svc().Get(ctx, id) }

// Create adds a draft message.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Item, error) {
	return s.svc().Create(ctx, a, in)
}

// Update replaces a draft's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Item, error) {
	return s.svc().Update(ctx, a, id, in)
}

// Delete soft-deletes a draft or scheduled message.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.svc().Delete(ctx, a, id)
}

// Publish delivers a draft now or schedules it for its send time.
func (s Service) Publish(ctx context.Context, a audit.Actor, id string) (Item, error) {
	return s.svc().Publish(ctx, a, id)
}

// Channels lists the channels a message can use and whether each is available.
func (s Service) Channels() []Channel { return s.svc().Channels() }

// Handlers returns the job handler for scheduled instant messages.
func (s Service) Handlers() map[string]jobs.Handler { return s.svc().Handlers() }

// GetMine returns a message that was delivered to the caller and marks it read (GET /me/instant-messages/{id}).
func (s Service) GetMine(ctx context.Context, a audit.Actor, id string) (Mine, error) {
	return s.svc().GetMine(ctx, a, id)
}
