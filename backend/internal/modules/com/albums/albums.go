// Package albums implements COM-02 Albums: the event albums the gallery (COM-01) shows. Rules (CTO defaults, see
// APPROVALS A-49):
//   - an album has an audience: staff only, the staff plus the families of the classes it is about, or the whole school;
//     an album with audience "classes" names at least one class, any other audience names none;
//   - a draft is seen by those who manage albums; publishing makes it visible to its audience and stamps liveOn once;
//   - a caller limited to class sections (a teacher) and assigned to at least one sees published albums meant for staff, everyone, or one of their own
//     classes, and their own albums including drafts; with no class section assigned they see nothing; they create albums only for their own classes (audience classes),
//     and change or delete only their own albums. Anything else answers as if it did not exist (404);
//   - deleting an album also removes its photos: their rows are retired, their files marked deleted and, after the
//     transaction commits, their objects (and thumbnails) removed from storage;
//   - families read albums through the gallery (COM-01), not here: the API refuses a parent or student scope on this resource.
package albums

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/storage"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ThumbSuffix is added to a photo's object key for its thumbnail (COM-01).
const ThumbSuffix = ".thumb"

// ErrNotFound is returned when the album does not exist in this institute or is outside the caller's view.
var ErrNotFound = resource.ErrNotFound

// Audiences and states.
const (
	AudienceStaff     = "staff"
	AudienceClasses   = "classes"
	AudienceInstitute = "institute"
	StateDraft        = "draft"
	StatePublished    = "published"
)

// Album is an album as the API shows it.
type Album struct {
	ID            string     `json:"id"`
	Code          string     `json:"code"`
	Title         string     `json:"title"`
	Category      *string    `json:"category"`
	Description   *string    `json:"description"`
	EventName     *string    `json:"eventName"`
	EventDate     string     `json:"eventDate"`
	EndsOn        *string    `json:"endsOn"`
	Venue         *string    `json:"venue"`
	Audience      string     `json:"audience"`
	Tags          []string   `json:"tags"`
	ClassIds      []string   `json:"classIds"`
	ClassNames    []string   `json:"classNames"`
	PhotoCount    int        `json:"photoCount"`
	State         string     `json:"state"`
	LiveOn        *time.Time `json:"liveOn"`
	CreatedByName *string    `json:"createdByName"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Title                                           string
	Category, Description, EventName, EndsOn, Venue *string
	EventDate, Audience, State                      string
	Tags, ClassIds                                  []string
}

// Filter narrows a list. From and To bound the event date (both inclusive).
type Filter struct{ State, Audience, Category, ClassID, From, To string }

const t = "albums"

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "title": "lower(title)", "eventDate": "event_date", "createdAt": "created_at"}

// DefaultSort shows the latest event first.
const DefaultSort = "-eventDate"

const classesOrdered = `FROM album_classes ac JOIN classes c ON c.tenant_id = ac.tenant_id AND c.id = ac.class_id
	WHERE ac.tenant_id = albums.tenant_id AND ac.album_id = albums.id ORDER BY c.name, c.id`

// PhotoCountExpr counts the album's live photos (COM-01).
const PhotoCountExpr = `(SELECT count(*) FROM album_photos p WHERE p.tenant_id = albums.tenant_id AND p.album_id = albums.id AND p.deleted_at IS NULL)::int`

const columns = `id::text, code, title, category, description, event_name, event_date::text, ends_on::text, venue, audience, tags,
	ARRAY(SELECT ac.class_id::text ` + classesOrdered + `), ARRAY(SELECT c.name ` + classesOrdered + `), ` + PhotoCountExpr + `, state, live_on,
	(SELECT u.display_name FROM users u WHERE u.tenant_id = albums.tenant_id AND u.id = albums.created_by), created_at, updated_at`

func scan(r resource.Scanner) (Album, error) {
	var a Album
	err := r.Scan(&a.ID, &a.Code, &a.Title, &a.Category, &a.Description, &a.EventName, &a.EventDate, &a.EndsOn, &a.Venue, &a.Audience,
		&a.Tags, &a.ClassIds, &a.ClassNames, &a.PhotoCount, &a.State, &a.LiveOn, &a.CreatedByName, &a.CreatedAt, &a.UpdatedAt)
	if a.Tags == nil {
		a.Tags = []string{}
	}
	return a, err
}

func validDate(s string) bool {
	_, err := time.Parse(crud.DateLayout, s)
	return err == nil
}

// Normalise trims and validates one album on its own; rules that need other records are in check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Title, in.EventDate = strings.TrimSpace(in.Title), strings.TrimSpace(in.EventDate)
	in.Audience, in.State = strings.TrimSpace(in.Audience), strings.TrimSpace(in.State)
	in.Category, in.Description, in.EventName = crud.TrimPtr(in.Category), crud.TrimPtr(in.Description), crud.TrimPtr(in.EventName)
	in.EndsOn, in.Venue = crud.TrimPtr(in.EndsOn), crud.TrimPtr(in.Venue)
	errs.Required("title", "a title", in.Title, 150)
	errs.Optional("category", "the category", in.Category, 60)
	errs.Optional("description", "the description", in.Description, 1000)
	errs.Optional("eventName", "the event", in.EventName, 150)
	errs.Optional("venue", "the venue", in.Venue, 150)
	errs.Choice("audience", in.Audience, AudienceStaff, AudienceClasses, AudienceInstitute)
	errs.Choice("state", in.State, StateDraft, StatePublished)
	dateOK := validDate(in.EventDate)
	if !dateOK {
		errs.Add("eventDate", "invalid_date", "Enter the event date as YYYY-MM-DD.")
	}
	switch {
	case in.EndsOn != nil && !validDate(*in.EndsOn):
		errs.Add("endsOn", "invalid_date", "Enter the end date as YYYY-MM-DD.")
	case in.EndsOn != nil && dateOK && *in.EndsOn < in.EventDate:
		errs.Add("endsOn", "before_start", "The event cannot end before it starts.")
	}
	tags := make([]string, 0, len(in.Tags))
	for _, tag := range in.Tags {
		if tag = strings.TrimSpace(tag); tag == "" {
			continue
		}
		if utf8.RuneCountInString(tag) > 40 {
			errs.Add("tags", "too_long", "A tag can be at most 40 characters.")
		}
		if !slices.ContainsFunc(tags, func(x string) bool { return strings.EqualFold(x, tag) }) {
			tags = append(tags, tag)
		}
	}
	if len(tags) > 10 {
		errs.Add("tags", "too_many", "Use at most 10 tags.")
	}
	in.Tags = tags
	ids := make([]string, 0, len(in.ClassIds))
	for _, id := range in.ClassIds {
		id = strings.TrimSpace(id)
		if !refs.IsUUID(id) {
			errs.Add("classIds", "not_found", "One of these classes does not exist.")
			continue
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	in.ClassIds = ids
	switch {
	case in.Audience == AudienceClasses && len(ids) == 0:
		errs.Add("classIds", "required", "Choose the classes this album is about.")
	case in.Audience != AudienceClasses && len(ids) > 0:
		errs.Add("classIds", "not_allowed", "Classes apply only when the audience is classes.")
	}
	return in, errs.OrNil()
}

type actorKey struct{}

// WithActor lets the checks know who writes; the resource engine passes the actor to audit only.
func WithActor(ctx context.Context, a audit.Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a.UserID)
}

func actorID(ctx context.Context) string { s, _ := ctx.Value(actorKey{}).(string); return s }

// limited returns the caller's class-section limit (a teacher), if one applies.
func limited(ctx context.Context) ([]string, bool) { return scope.ClassSections(ctx) }

// OwnerOnly (also used by the gallery for photos) refuses, as not found, an album the limited caller did not create. It must run inside the write transaction.
func OwnerOnly(ctx context.Context, tx pgx.Tx, id string) error {
	if _, ok := limited(ctx); !ok {
		return nil
	}
	var mine bool
	err := tx.QueryRow(ctx, `SELECT created_by IS NOT DISTINCT FROM NULLIF($2, '')::uuid FROM albums WHERE id::text = $1 AND deleted_at IS NULL`,
		id, actorID(ctx)).Scan(&mine)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !mine) {
		return ErrNotFound
	}
	return err
}

func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	if id != "" {
		if err := OwnerOnly(ctx, tx, id); err != nil {
			return err
		}
	}
	var fe crud.FieldErrors
	for _, c := range in.ClassIds {
		if err := refs.Live(ctx, tx, &fe, "classIds", "classes", c); err != nil {
			return err
		}
	}
	if sections, ok := limited(ctx); ok {
		if in.Audience != AudienceClasses {
			fe.Add("audience", "not_allowed", "You can share an album with your own classes only.")
		}
		var mine []string
		rows, err := tx.Query(ctx, `SELECT DISTINCT class_id::text FROM class_section_mappings WHERE id::text = ANY($1) AND deleted_at IS NULL`, sections)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return err
			}
			mine = append(mine, c)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range in.ClassIds {
			if !slices.Contains(mine, c) {
				// another teacher's class is reported exactly like a missing one
				fe.Add("classIds", "not_found", "One of these classes does not exist.")
				break
			}
		}
	}
	return fe.OrNil()
}

// afterWrite replaces the class links. liveOn is stamped by a trigger: the first time an album is published, cleared when it goes back to draft.
func afterWrite(ctx context.Context, tx pgx.Tx, a audit.Actor, id string, in Input) error {
	if _, err := tx.Exec(ctx, `DELETE FROM album_classes WHERE album_id::text = $1`, id); err != nil {
		return err
	}
	if len(in.ClassIds) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO album_classes (tenant_id, album_id, class_id)
			SELECT app_current_tenant(), $1::uuid, c::uuid FROM unnest($2::text[]) AS c`, id, in.ClassIds); err != nil {
			return err
		}
	}
	// the engine audits the row before the links exist, so the classes are recorded on their own
	return audit.Record(ctx, tx, a, audit.Entry{Action: "albums.classes", ResourceType: "album", ResourceID: id, After: map[string]any{"classIds": in.ClassIds}})
}

// TeacherCond is what a caller limited to class sections may see: their own albums, and published albums for staff,
// everyone or one of their own classes. Assigned to no section, they see nothing (the rule every class-section limit
// follows); a parent's account also arrives here, which keeps staff-only albums from them.
func TeacherCond(userID string, sections []string) resource.Cond {
	if len(sections) == 0 {
		return resource.Cond{SQL: "false"}
	}
	return resource.Cond{SQL: `(created_by = NULLIF(?, '')::uuid OR (state = 'published' AND (audience <> 'classes' OR EXISTS (
		SELECT 1 FROM album_classes ac JOIN class_section_mappings m ON m.tenant_id = ac.tenant_id AND m.class_id = ac.class_id
		WHERE ac.tenant_id = albums.tenant_id AND ac.album_id = albums.id AND m.id::text = ANY(?)))))`,
		Args: []any{userID, sections}}
}

func visible(ctx context.Context) (resource.Cond, bool) {
	sections, ok := limited(ctx)
	if !ok {
		return resource.Cond{}, false
	}
	return TeacherCond(actorID(ctx), sections), true
}

var spec = resource.Spec[Album, Input]{
	Table: t, Action: "albums", ResourceType: "album",
	Columns: columns, Scan: scan, ID: func(a Album) string { return a.ID },
	WriteColumns: []string{"title", "category", "description", "event_name", "event_date", "ends_on", "venue", "audience", "tags", "state"},
	Args: func(in Input) []any {
		return []any{in.Title, in.Category, in.Description, in.EventName, in.EventDate, in.EndsOn, in.Venue, in.Audience, in.Tags, in.State}
	},
	SearchColumns: []string{"code", "title", "category", "event_name", "venue", "description"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise:    Normalise,
	Check:        check,
	AfterWrite:   afterWrite,
	BeforeDelete: beforeDelete,
	Restrict:     visible,
	Constraints: map[string]crud.FieldError{
		"albums_dates_ck": {Field: "endsOn", Code: "before_start", Message: "The event cannot end before it starts."},
	},
}

type purgeKey struct{}

// purged collects the object keys of the photos an album delete retired, to remove them once the transaction commits.
type purged struct {
	actor audit.Actor
	keys  []string
}

// beforeDelete refuses an album the caller may not change, then retires its photos inside the delete transaction.
func beforeDelete(ctx context.Context, tx pgx.Tx, id string) error {
	if err := OwnerOnly(ctx, tx, id); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `UPDATE album_photos p SET deleted_at = now(), deleted_by = NULLIF($2, '')::uuid
		FROM files f WHERE p.album_id = $1::uuid AND p.deleted_at IS NULL AND f.tenant_id = p.tenant_id AND f.id = p.file_id
		RETURNING f.id::text, f.object_key`, id, actorID(ctx))
	if err != nil {
		return err
	}
	var fileIDs, keys []string
	for rows.Next() {
		var fid, key string
		if err := rows.Scan(&fid, &key); err != nil {
			rows.Close()
			return err
		}
		fileIDs, keys = append(fileIDs, fid), append(keys, key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(fileIDs) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE files SET status = 'deleted', deleted_at = now() WHERE id::text = ANY($1)`, fileIDs); err != nil {
		return err
	}
	p, ok := ctx.Value(purgeKey{}).(*purged)
	if !ok {
		return nil
	}
	p.keys = append(p.keys, keys...)
	return audit.Record(ctx, tx, p.actor, audit.Entry{Action: "albums.photos_removed", ResourceType: "album", ResourceID: id, After: map[string]any{"photos": len(fileIDs)}})
}

// Service reads and writes albums. Store, when set, is where deleted albums' photo objects are removed from.
type Service struct {
	DB    tenancy.Beginner
	Store storage.Store
}

func (s Service) store() resource.Store[Album, Input] {
	return resource.Store[Album, Input]{DB: s.DB, Spec: spec}
}

func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	for _, c := range []struct{ sql, v string }{
		{"state = ?", f.State}, {"audience = ?", f.Audience}, {"lower(category) = lower(?)", f.Category},
		{"event_date >= ?::date", f.From}, {"event_date <= ?::date", f.To},
		{"EXISTS (SELECT 1 FROM album_classes ac WHERE ac.tenant_id = albums.tenant_id AND ac.album_id = albums.id AND ac.class_id::text = ?)", f.ClassID},
	} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.sql, Args: []any{c.v}})
		}
	}
	return conds
}

// ListAudited returns one page. The read is audited with the paging and filters, never the search text.
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Album], error) {
	meta := map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "", "state": f.State, "audience": f.Audience, "classId": f.ClassID}
	return s.store().ListAudited(WithActor(ctx, a), a, meta, q, filterConds(f)...)
}

// View returns one album; the read is audited. One outside the caller's view is not found.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Album, error) {
	return s.store().View(WithActor(ctx, a), a, id)
}

// Create adds an album. The album is read back after the write so the response lists its classes.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Album, error) {
	out, err := s.store().Create(WithActor(ctx, a), a, in)
	if err != nil {
		return out, err
	}
	return s.store().Get(ctx, out.ID)
}

// Update replaces an album's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Album, error) {
	out, err := s.store().Update(WithActor(ctx, a), a, id, in)
	if err != nil {
		return out, err
	}
	return s.store().Get(ctx, id)
}

// Delete soft-deletes an album and its photos, then removes the photos' objects from storage. The rows are already
// retired when the objects go, so a failed removal leaves only a private object with an unguessable name.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	p := &purged{actor: a}
	if err := s.store().Delete(context.WithValue(WithActor(ctx, a), purgeKey{}, p), a, id); err != nil {
		return err
	}
	if s.Store != nil {
		for _, k := range p.keys {
			_ = s.Store.Remove(ctx, k)
			_ = s.Store.Remove(ctx, k+ThumbSuffix)
		}
	}
	return nil
}
