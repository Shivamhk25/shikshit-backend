package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/com/gallery"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// GalleryService is what the gallery and album photo operations need (gallery.Service satisfies it).
type GalleryService interface {
	List(ctx context.Context, a audit.Actor, v gallery.Viewer, q crud.ListQuery, category string) (crud.Page[gallery.Album], error)
	Get(ctx context.Context, a audit.Actor, v gallery.Viewer, albumID string) (gallery.Detail, error)
	PhotoLink(ctx context.Context, a audit.Actor, v gallery.Viewer, albumID, photoID string, thumbnail bool) (gallery.Link, error)
	BeginUpload(ctx context.Context, a audit.Actor, albumID, contentType string, size int64) (gallery.Upload, error)
	AddPhoto(ctx context.Context, a audit.Actor, albumID, fileID string, caption *string) (gallery.Photo, error)
	DeletePhoto(ctx context.Context, a audit.Actor, albumID, photoID string) error
	Settings(ctx context.Context) (gallery.Settings, error)
	SetPhotosEnabled(ctx context.Context, a audit.Actor, on bool) (gallery.Settings, error)
}

// galleryFail answers a gallery operation with a problem the generated responses do not list: 403 gallery_disabled while
// the school has photos switched off.
type galleryFail gen.Problem

func (f galleryFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f galleryFail) VisitListGalleryResponse(w http.ResponseWriter) error         { return f.write(w) }
func (f galleryFail) VisitGetGalleryAlbumResponse(w http.ResponseWriter) error     { return f.write(w) }
func (f galleryFail) VisitGetGalleryPhotoLinkResponse(w http.ResponseWriter) error { return f.write(w) }
func (f galleryFail) VisitBeginAlbumPhotoUploadResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f galleryFail) VisitAddAlbumPhotoResponse(w http.ResponseWriter) error { return f.write(w) }

func galleryDisabled(err error) (galleryFail, bool) {
	if errors.Is(err, gallery.ErrDisabled) {
		return galleryFail(problemBody(http.StatusForbidden, "gallery_disabled", err.Error())), true
	}
	return galleryFail{}, false
}

// GetGallerySettings implements GET /gallery-settings.
func (h *Handler) GetGallerySettings(ctx context.Context, _ gen.GetGallerySettingsRequestObject) (gen.GetGallerySettingsResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	st, err := h.gallery.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetGallerySettings200JSONResponse{PhotosEnabled: st.PhotosEnabled}, nil
}

// SetGallerySettings implements PUT /gallery-settings.
func (h *Handler) SetGallerySettings(ctx context.Context, req gen.SetGallerySettingsRequestObject) (gen.SetGallerySettingsResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	if req.Body == nil {
		return gen.SetGallerySettings400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "photosEnabled is required")}, nil
	}
	st, err := h.gallery.SetPhotosEnabled(ctx, actorFrom(ctx), req.Body.PhotosEnabled)
	if err != nil {
		return nil, err
	}
	return gen.SetGallerySettings200JSONResponse{PhotosEnabled: st.PhotosEnabled}, nil
}

// WithGallery enables the gallery and album photo operations (COM-01). Without it they answer 503.
func WithGallery(s GalleryService) Option { return func(h *Handler) { h.gallery = s } }

var gallerySorts = crud.Sorts{"eventDate": "event_date"}

// galleryViewer says who is looking, from the caller's access. Order matters: a school-wide grant sees everything; a
// parent or student account (its person link) sees what families see, whatever scopes its roles hold; an account whose
// every scope is a class section is a teacher; anything else sees nothing.
func galleryViewer(ctx context.Context) gallery.Viewer {
	a, ok := AccessFrom(ctx)
	if !ok {
		return gallery.Viewer{}
	}
	v := gallery.Viewer{UserID: a.UserID}
	scopes := a.Effective.Scopes["com.gallery"]
	switch {
	case contains(scopes, authz.ScopeTenant):
		v.Kind = gallery.KindManager
	case a.PersonType != nil && (*a.PersonType == "guardian" || *a.PersonType == "student"):
		v.Kind = gallery.KindFamily
	default:
		v.Kind, v.Sections = gallery.KindTeacher, []string{}
		for _, sc := range scopes {
			ref, ok := strings.CutPrefix(sc, "class_section:")
			if !ok {
				return gallery.Viewer{UserID: a.UserID}
			}
			v.Sections = append(v.Sections, ref)
		}
	}
	return v
}

func toGenGalleryAlbum(a gallery.Album) gen.GalleryAlbum {
	return gen.GalleryAlbum{Id: mustUUID(a.ID), Code: a.Code, Title: a.Title, Category: a.Category, EventName: a.EventName,
		EventDate: apiDate(a.EventDate), EndsOn: apiDatePtr(a.EndsOn), Venue: a.Venue, Description: a.Description,
		ClassNames: strList(a.ClassNames), PhotoCount: a.PhotoCount, CoverPhotoId: uuidPtr(a.CoverPhotoID), State: gen.GalleryAlbumState(a.State)}
}

func toGenAlbumPhoto(p gallery.Photo) gen.AlbumPhoto {
	return gen.AlbumPhoto{Id: mustUUID(p.ID), AlbumId: mustUUID(p.AlbumID), Caption: p.Caption, ContentType: gen.AlbumPhotoContentType(p.ContentType),
		SizeBytes: p.SizeBytes, AddedAt: p.AddedAt, AddedByName: p.AddedByName}
}

// ListGallery implements GET /gallery.
func (h *Handler) ListGallery(ctx context.Context, req gen.ListGalleryRequestObject) (gen.ListGalleryResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, nil, req.Params.Q, gallerySorts, "-eventDate")
	if qerr != nil {
		return gen.ListGallery400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(qerr))}, nil
	}
	category := ""
	if req.Params.Category != nil {
		category = strings.TrimSpace(*req.Params.Category)
	}
	p, err := h.gallery.List(ctx, actorFrom(ctx), galleryViewer(ctx), q, category)
	if f, ok := galleryDisabled(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.GalleryAlbumPage{Items: make([]gen.GalleryAlbum, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenGalleryAlbum(it)
	}
	return gen.ListGallery200JSONResponse(out), nil
}

// GetGalleryAlbum implements GET /gallery/{albumId}.
func (h *Handler) GetGalleryAlbum(ctx context.Context, req gen.GetGalleryAlbumRequestObject) (gen.GetGalleryAlbumResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	d, err := h.gallery.Get(ctx, actorFrom(ctx), galleryViewer(ctx), req.AlbumId.String())
	if f, ok := galleryDisabled(err); ok {
		return f, nil
	}
	if errors.Is(err, resource.ErrNotFound) {
		return gen.GetGalleryAlbum404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	a := toGenGalleryAlbum(d.Album)
	out := gen.GalleryAlbumDetail{Id: a.Id, Code: a.Code, Title: a.Title, Category: a.Category, EventName: a.EventName, EventDate: a.EventDate,
		EndsOn: a.EndsOn, Venue: a.Venue, Description: a.Description, ClassNames: a.ClassNames, PhotoCount: a.PhotoCount,
		CoverPhotoId: a.CoverPhotoId, State: gen.GalleryAlbumDetailState(a.State), Photos: make([]gen.AlbumPhoto, len(d.Photos))}
	for i, p := range d.Photos {
		out.Photos[i] = toGenAlbumPhoto(p)
	}
	return gen.GetGalleryAlbum200JSONResponse(out), nil
}

// GetGalleryPhotoLink implements GET /gallery/{albumId}/photos/{photoId}/link.
func (h *Handler) GetGalleryPhotoLink(ctx context.Context, req gen.GetGalleryPhotoLinkRequestObject) (gen.GetGalleryPhotoLinkResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	if v := req.Params.Variant; v != nil && *v != "full" && *v != "thumbnail" {
		return gen.GetGalleryPhotoLink400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "variant must be full or thumbnail")}, nil
	}
	thumb := req.Params.Variant != nil && string(*req.Params.Variant) == "thumbnail"
	l, err := h.gallery.PhotoLink(ctx, actorFrom(ctx), galleryViewer(ctx), req.AlbumId.String(), req.PhotoId.String(), thumb)
	if f, ok := galleryDisabled(err); ok {
		return f, nil
	}
	if errors.Is(err, resource.ErrNotFound) {
		return gen.GetGalleryPhotoLink404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetGalleryPhotoLink200JSONResponse{Url: l.URL, ContentType: l.ContentType, ExpiresAt: l.ExpiresAt}, nil
}

// BeginAlbumPhotoUpload implements POST /albums/{albumId}/photos/upload.
func (h *Handler) BeginAlbumPhotoUpload(ctx context.Context, req gen.BeginAlbumPhotoUploadRequestObject) (gen.BeginAlbumPhotoUploadResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	if req.Body == nil {
		return gen.BeginAlbumPhotoUpload400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "contentType and sizeBytes are required")}, nil
	}
	u, err := h.gallery.BeginUpload(ctx, actorFrom(ctx), req.AlbumId.String(), string(req.Body.ContentType), req.Body.SizeBytes)
	if f, ok := galleryDisabled(err); ok {
		return f, nil
	}
	switch {
	case errors.Is(err, gallery.ErrNotAllowed):
		return gen.BeginAlbumPhotoUpload400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("not_allowed", err.Error())}, nil
	case errors.Is(err, resource.ErrNotFound):
		return gen.BeginAlbumPhotoUpload404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.BeginAlbumPhotoUpload201JSONResponse{FileId: mustUUID(u.FileID), UploadUrl: u.URL, Headers: u.Headers, ExpiresAt: u.ExpiresAt}, nil
}

// AddAlbumPhoto implements POST /albums/{albumId}/photos.
func (h *Handler) AddAlbumPhoto(ctx context.Context, req gen.AddAlbumPhotoRequestObject) (gen.AddAlbumPhotoResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	if req.Body == nil {
		return gen.AddAlbumPhoto400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "fileId is required")}, nil
	}
	p, err := h.gallery.AddPhoto(ctx, actorFrom(ctx), req.AlbumId.String(), req.Body.FileId.String(), req.Body.Caption)
	if f, ok := galleryDisabled(err); ok {
		return f, nil
	}
	var fe crud.FieldErrors
	var conflict resource.ConflictError
	switch {
	case errors.As(err, &fe):
		return gen.AddAlbumPhoto400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, gallery.ErrBadUpload):
		return gen.AddAlbumPhoto400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("bad_upload", err.Error())}, nil
	case errors.Is(err, resource.ErrNotFound):
		return gen.AddAlbumPhoto404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case errors.As(err, &conflict):
		return gen.AddAlbumPhoto409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problemBody(http.StatusConflict, conflict.Code, conflict.Message))}, nil
	case err != nil:
		return nil, err
	}
	return gen.AddAlbumPhoto201JSONResponse(toGenAlbumPhoto(p)), nil
}

// DeleteAlbumPhoto implements DELETE /albums/{albumId}/photos/{photoId}.
func (h *Handler) DeleteAlbumPhoto(ctx context.Context, req gen.DeleteAlbumPhotoRequestObject) (gen.DeleteAlbumPhotoResponseObject, error) {
	if h.gallery == nil {
		return nil, errStorageNotConfigured
	}
	err := h.gallery.DeletePhoto(ctx, actorFrom(ctx), req.AlbumId.String(), req.PhotoId.String())
	if errors.Is(err, resource.ErrNotFound) {
		return gen.DeleteAlbumPhoto404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.DeleteAlbumPhoto204Response{}, nil
}
