// Package broadcast is the engine behind the notices a school sends to an audience: circulars (COM-06) and, later,
// instant messages (COM-04). Each kind has its own tables (a Kind names them) and its own permissions; the rules are
// the same, so they live here once.
//
// A notice is written as a draft and then published. Publishing delivers it at once, or at its send time through a
// background job. Delivery reuses what the platform already has: the notification inbox (package notify, channel
// in_app) and the email queue (package messaging, channel email). Rules (CTO defaults, decision 0041):
//   - a limited caller changes, publishes and deletes only the notices they created (others answer 404);
//   - only a draft can be changed; a scheduled or sent notice answers 409 not_draft; a sent notice cannot be deleted;
//   - a caller limited to class sections (a teacher) sees, writes and publishes only notices whose audience is class
//     sections among their own; any other notice answers as if it did not exist (404);
//   - the people reached are fixed when it is delivered (<kind>_recipients), so later role or class changes do not
//     rewrite who was told.
package broadcast

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/messaging"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Kind names the tables and labels of one sort of notice. Every value is a constant in code, never request text.
type Kind struct {
	Table, RecipientTable string // "circulars", "circular_recipients"
	Action, ResourceType  string // audit names: "circulars" gives circulars.create
	NotifyKind            string // kind of the in-app notification, "com.circular"
	Job                   string // job kind of a scheduled delivery
	Path                  string // where the app shows one, for the notification link: "/circulars"
	// A circular needs a title; an instant message's headline is optional (the notification and the email then use
	// FallbackTitle). BodyMax caps the text: 5000 when zero (circulars), 1000 for instant messages.
	TitleOptional bool
	FallbackTitle string
	BodyMax       int
}

// Channel codes. The list is closed; GET .../channels says which ones the school can use.
const (
	ChannelInApp = "in_app"
	ChannelEmail = "email"
)

// Audience kinds, importance levels and statuses.
const (
	AudienceEveryone      = "everyone"
	AudienceRoles         = "roles"
	AudienceClassSections = "class_sections"

	StatusDraft     = "draft"
	StatusScheduled = "scheduled"
	StatusSent      = "sent"
)

// Conflicts the service answers with (409).
var (
	ErrNotFound    = resource.ErrNotFound
	ErrNotDraft    = resource.ConflictError{Code: "not_draft", Message: "Only a draft can be changed. A scheduled or sent notice is fixed."}
	ErrAlreadySent = resource.ConflictError{Code: "already_sent", Message: "A sent notice is kept as a record and cannot be deleted."}
	ErrNoEmail     = resource.ConflictError{Code: "channel_unavailable", Message: "Email is not set up for this school yet."}
)

// Item is a notice as the API shows it.
type Item struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	Summary      *string    `json:"summary"`
	Importance   string     `json:"importance"`
	SendAt       *time.Time `json:"sendAt"`
	Channels     []string   `json:"channels"`
	AudienceKind string     `json:"audienceKind"`
	AudienceIds  []string   `json:"audienceIds"`
	Status       string     `json:"status"`
	SentAt       *time.Time `json:"sentAt"`
	ReachedCount int        `json:"reachedCount"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Title, Body  string
	Summary      *string
	Importance   string
	SendAt       *time.Time
	Channels     []string
	AudienceKind string
	AudienceIds  []string
}

// Filter narrows a list.
type Filter struct{ Status, Importance string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"title": "lower(title)", "importance": "importance", "sendAt": "send_at", "status": "status", "sentAt": "sent_at", "createdAt": "created_at"}

// DefaultSort shows the newest first.
const DefaultSort = "-createdAt"

// Normalise trims and validates one notice on its own; rules that need other records are in check.
func (k Kind) Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Title, in.Body = strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	in.Summary = crud.TrimPtr(in.Summary)
	if k.TitleOptional {
		errs.Optional("title", "the headline", &in.Title, 120)
	} else {
		errs.Required("title", "a title", in.Title, 120)
	}
	bodyMax := k.BodyMax
	if bodyMax == 0 {
		bodyMax = 5000
	}
	errs.Required("body", "the text", in.Body, bodyMax)
	errs.Optional("summary", "the summary", in.Summary, 200)
	if in.Importance == "" {
		in.Importance = "normal"
	}
	errs.Choice("importance", in.Importance, "normal", "important", "urgent")
	seen := map[string]bool{}
	channels := []string{}
	for _, c := range in.Channels {
		if c != ChannelInApp && c != ChannelEmail {
			errs.Add("channels", "invalid_choice", "Choose from: in_app, email.")
			break
		}
		if !seen[c] {
			seen[c] = true
			channels = append(channels, c)
		}
	}
	if len(channels) == 0 {
		errs.Add("channels", "required", "Choose how it should go.")
	}
	in.Channels = channels
	ids := []string{}
	seen = map[string]bool{}
	for _, id := range in.AudienceIds {
		id = strings.ToLower(strings.TrimSpace(id))
		if !refs.IsUUID(id) {
			errs.Add("audienceIds", "not_found", "One of the choices does not exist.")
			break
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	in.AudienceIds = ids
	switch {
	case in.AudienceKind == AudienceEveryone && len(ids) > 0:
		errs.Add("audienceIds", "not_allowed", "Everyone needs no choices.")
	case (in.AudienceKind == AudienceRoles || in.AudienceKind == AudienceClassSections) && len(ids) == 0:
		errs.Add("audienceIds", "required", "Choose who it is for.")
	case in.AudienceKind != AudienceEveryone && in.AudienceKind != AudienceRoles && in.AudienceKind != AudienceClassSections:
		errs.Add("audienceKind", "invalid_choice", "Choose one of: everyone, roles, class_sections.")
	}
	return in, errs.OrNil()
}

// Service reads, writes, publishes and delivers one kind of notice. Mail is nil when no mail server is configured;
// the email channel is then refused.
type Service struct {
	Kind Kind
	DB   tenancy.Beginner
	Mail *messaging.Outbox
	Now  func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// limit is the caller's class-section limit: the ids they may address, and whether a limit applies.
func limit(ctx context.Context) ([]string, bool) { return scope.ClassSections(ctx) }

// withinLimit is the list condition that keeps a limited caller to notices addressed to their own class sections only.
func (s Service) withinLimit(ctx context.Context) (resource.Cond, bool) {
	ids, limited := limit(ctx)
	if !limited {
		return resource.Cond{}, false
	}
	return resource.Cond{SQL: `audience_kind = 'class_sections' AND audience_ids::text[] <@ ?::text[]`, Args: []any{ids}}, true
}

const columns = `id::text, title, body, summary, importance, send_at, channels, audience_kind, audience_ids::text[],
	status, sent_at, reached_count, created_at, updated_at`

func scan(r resource.Scanner) (Item, error) {
	var i Item
	err := r.Scan(&i.ID, &i.Title, &i.Body, &i.Summary, &i.Importance, &i.SendAt, &i.Channels, &i.AudienceKind, &i.AudienceIds,
		&i.Status, &i.SentAt, &i.ReachedCount, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

// visible reports (inside tx) whether the notice exists and the caller may change it, and its status. A caller limited
// to class sections may change only the notices they created themselves (a colleague's notice for the same class
// section answers as if it did not exist); actorID is that caller's user id.
func (s Service) visible(ctx context.Context, tx pgx.Tx, id, actorID string) (string, error) {
	sql, args := `SELECT status FROM `+s.Kind.Table+` WHERE id::text = $1 AND deleted_at IS NULL`, []any{id}
	if c, ok := s.withinLimit(ctx); ok {
		sql, args = sql+" AND "+strings.Replace(c.SQL, "?", "$2", 1)+" AND created_by::text = $3", append(args, c.Args...)
		args = append(args, actorID)
	}
	var status string
	err := tx.QueryRow(ctx, sql+` FOR UPDATE`, args...).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

// check runs inside the write transaction after Normalise.
func (s Service) check(actorID string) func(context.Context, pgx.Tx, string, Input) error {
	return func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		return s.checkAs(ctx, tx, id, in, actorID)
	}
}

func (s Service) checkAs(ctx context.Context, tx pgx.Tx, id string, in Input, actorID string) error {
	if id != "" {
		status, err := s.visible(ctx, tx, id, actorID)
		if err != nil {
			return err
		}
		if status != StatusDraft {
			return ErrNotDraft
		}
	}
	var fe crud.FieldErrors
	if ids, limited := limit(ctx); limited {
		if in.AudienceKind != AudienceClassSections {
			fe.Add("audienceKind", "not_allowed", "You can send only to your own class sections.")
		} else {
			mine := map[string]bool{}
			for _, m := range ids {
				mine[m] = true
			}
			for _, a := range in.AudienceIds {
				if !mine[a] {
					// another teacher's class section is reported exactly like a missing one
					fe.Add("audienceIds", "not_found", "One of the choices does not exist.")
					break
				}
			}
		}
	}
	if len(fe) == 0 && in.AudienceKind != AudienceEveryone {
		table := "roles"
		if in.AudienceKind == AudienceClassSections {
			table = "class_section_mappings"
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id::text = ANY($1) AND deleted_at IS NULL`, in.AudienceIds).Scan(&n); err != nil {
			return err
		}
		if n != len(in.AudienceIds) {
			fe.Add("audienceIds", "not_found", "One of the choices does not exist.")
		}
	}
	if s.Mail == nil {
		for _, c := range in.Channels {
			if c == ChannelEmail {
				fe.Add("channels", "unavailable", "Email is not set up for this school yet.")
			}
		}
	}
	return fe.OrNil()
}

func (s Service) spec(actorID string) resource.Spec[Item, Input] {
	k := s.Kind
	return resource.Spec[Item, Input]{
		Table: k.Table, Action: k.Action, ResourceType: k.ResourceType,
		Columns: columns, Scan: scan, ID: func(i Item) string { return i.ID },
		WriteColumns: []string{"title", "body", "summary", "importance", "send_at", "channels", "audience_kind", "audience_ids"},
		Args: func(in Input) []any {
			return []any{in.Title, in.Body, in.Summary, in.Importance, in.SendAt, in.Channels, in.AudienceKind, in.AudienceIds}
		},
		SearchColumns: []string{"title", "summary", "body"},
		Sorts:         SortKeys, DefaultSort: DefaultSort,
		Normalise: k.Normalise, Check: s.check(actorID),
		// The audit trail keeps the facts about a notice, never its title, body or audience ids (free text the school
		// wrote, and names of people it is addressed to).
		AuditView: func(i Item) any {
			return map[string]any{"id": i.ID, "audienceKind": i.AudienceKind, "audienceCount": len(i.AudienceIds), "channels": i.Channels,
				"importance": i.Importance, "status": i.Status, "titleLen": utf8.RuneCountInString(i.Title), "bodyLen": utf8.RuneCountInString(i.Body)}
		},
		BeforeDelete: func(ctx context.Context, tx pgx.Tx, id string) error {
			status, err := s.visible(ctx, tx, id, actorID)
			if err != nil {
				return err
			}
			if status == StatusSent {
				return ErrAlreadySent
			}
			return nil
		},
	}
}

func (s Service) store(actorID string) resource.Store[Item, Input] {
	return resource.Store[Item, Input]{DB: s.DB, Spec: s.spec(actorID)}
}

// List returns one page, narrowed to a limited caller's class sections.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Item], error) {
	var conds []resource.Cond
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	if f.Importance != "" {
		conds = append(conds, resource.Cond{SQL: "importance = ?", Args: []any{f.Importance}})
	}
	if c, ok := s.withinLimit(ctx); ok {
		conds = append(conds, c)
	}
	return s.store("").List(ctx, q, conds...)
}

// Get returns one notice; one outside a limited caller's class sections is not found.
func (s Service) Get(ctx context.Context, id string) (Item, error) {
	var out Item
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		where, args := "id::text = $1", []any{id}
		if c, ok := s.withinLimit(ctx); ok {
			where, args = where+" AND "+strings.Replace(c.SQL, "?", "$2", 1), append(args, c.Args...)
		}
		i, found, err := s.store("").FindIn(ctx, tx, where, args...)
		if err == nil && !found {
			err = ErrNotFound
		}
		out = i
		return err
	})
	return out, err
}

// Create adds a draft.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Item, error) {
	return s.store(a.UserID).Create(ctx, a, in)
}

// Update replaces a draft's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Item, error) {
	return s.store(a.UserID).Update(ctx, a, id, in)
}

// Delete soft-deletes a draft or a scheduled notice.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store(a.UserID).Delete(ctx, a, id)
}

// Channel is one way a notice can go, and whether this school can use it now.
type Channel struct {
	Code      string
	Label     string
	Available bool
}

// Channels lists every channel; email is available only when a mail server is configured.
func (s Service) Channels() []Channel {
	return []Channel{
		{Code: ChannelInApp, Label: "In the app", Available: true},
		{Code: ChannelEmail, Label: "Email", Available: s.Mail != nil},
	}
}
