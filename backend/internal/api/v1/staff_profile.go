package apiv1

// STF-02 My profile and documents (staff): written by hand. The middleware checks stf.my_profile.* (403 without it;
// Parent and Student roles do not hold it). Everything under /me works on the signed-in account only: the handlers
// pass the principal's user id to the services, which filter by it, so another person's document id answers 404.
// The admin read of a staff member's documents (/users/{userId}/documents) needs iam.users.view. Every read is audited
// by the services.

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stf/profile"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/files"
)

// StaffProfileService is what the profile operations need (profile.Service satisfies it).
type StaffProfileService interface {
	Get(ctx context.Context, a audit.Actor, userID string) (profile.Profile, error)
	Update(ctx context.Context, a audit.Actor, userID string, c profile.Change) (profile.Profile, error)
}

// StaffDocumentService is what the staff document operations need (files.Service satisfies it).
type StaffDocumentService interface {
	BeginStaffDocument(ctx context.Context, a audit.Actor, userID, contentType string, size int64) (files.Upload, error)
	AddStaffDocument(ctx context.Context, a audit.Actor, userID, fileID, title string) (files.StaffDocument, error)
	ListStaffDocuments(ctx context.Context, a audit.Actor, userID string) ([]files.StaffDocument, error)
	StaffDocumentLink(ctx context.Context, a audit.Actor, userID, documentID string) (files.DocumentDownload, error)
	DeleteStaffDocument(ctx context.Context, a audit.Actor, userID, documentID string) error
}

// WithStaffProfiles enables GET and PATCH /me/profile. Without it they answer 501.
func WithStaffProfiles(s StaffProfileService) Option { return func(h *Handler) { h.staffProfiles = s } }

func init() {
	for op, perm := range map[string]string{
		"GetMyStaffProfile": "stf.my_profile.view", "UpdateMyStaffProfile": "stf.my_profile.edit",
		"BeginMyStaffDocumentUpload": "stf.my_profile.create", "AddMyStaffDocument": "stf.my_profile.create",
		"ListMyStaffDocuments": "stf.my_profile.view", "GetMyStaffDocumentDownload": "stf.my_profile.view",
		"DeleteMyStaffDocument":  "stf.my_profile.delete",
		"ListUserStaffDocuments": "iam.users.view", "GetUserStaffDocumentDownload": "iam.users.view",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "stf"}
		// a staff member's ID proofs and personal details: a read-only support visit does not open them
		documentOperations[op] = true
	}
}

func stfUnauthenticated() gen.UnauthorizedApplicationProblemPlusJSONResponse {
	return gen.UnauthorizedApplicationProblemPlusJSONResponse(problemBody(http.StatusUnauthorized, "unauthenticated", "Sign in again."))
}

func toGenStaffProfile(p profile.Profile) gen.StaffProfile {
	out := gen.StaffProfile{UserId: mustUUID(p.UserID), LegalName: p.LegalName, LoginEmail: p.LoginEmail, Roles: p.Roles,
		StaffType: p.StaffType, EmployeeCode: p.EmployeeCode, PreferredName: p.PreferredName, PersonalPhone: p.PersonalPhone,
		PersonalEmail: p.PersonalEmail, Address: p.Address, EmergencyContacts: make([]gen.EmergencyContact, len(p.EmergencyContacts))}
	if p.JoinedOn != nil {
		out.JoinedOn = &openapi_types.Date{Time: *p.JoinedOn}
	}
	for i, c := range p.EmergencyContacts {
		out.EmergencyContacts[i] = gen.EmergencyContact{Name: c.Name, Relation: c.Relation, Phone: c.Phone}
	}
	return out
}

func toGenStaffDocument(d files.StaffDocument) gen.StaffDocument {
	out := gen.StaffDocument{Id: mustUUID(d.ID), UserId: mustUUID(d.UserID), Title: d.Title,
		ContentType: gen.StaffDocumentContentType(d.ContentType), SizeBytes: d.SizeBytes, UploadedAt: d.UploadedAt}
	if d.UploadedBy != "" {
		out.UploadedBy = &d.UploadedBy
	}
	return out
}

func toGenStaffDocuments(list []files.StaffDocument) gen.StaffDocumentList {
	out := gen.StaffDocumentList{Items: make([]gen.StaffDocument, len(list))}
	for i, d := range list {
		out.Items[i] = toGenStaffDocument(d)
	}
	return out
}

func toGenDocumentLink(d files.DocumentDownload) gen.StudentDocumentLink {
	return gen.StudentDocumentLink{Url: d.URL, ContentType: d.ContentType, Disposition: gen.StudentDocumentLinkDisposition(d.Disposition), ExpiresAt: d.ExpiresAt}
}

// GetMyStaffProfile implements GET /me/profile.
func (h *Handler) GetMyStaffProfile(ctx context.Context, _ gen.GetMyStaffProfileRequestObject) (gen.GetMyStaffProfileResponseObject, error) {
	if h.staffProfiles == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyStaffProfile401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	p, err := h.staffProfiles.Get(ctx, actorFrom(ctx), uid)
	switch {
	case errors.Is(err, profile.ErrNotFound):
		return gen.GetMyStaffProfile404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetMyStaffProfile200JSONResponse(toGenStaffProfile(p)), nil
}

// UpdateMyStaffProfile implements PATCH /me/profile. Any field outside the self-edit fields is refused before anything
// changes.
func (h *Handler) UpdateMyStaffProfile(ctx context.Context, req gen.UpdateMyStaffProfileRequestObject) (gen.UpdateMyStaffProfileResponseObject, error) {
	if h.staffProfiles == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.UpdateMyStaffProfile401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	if req.Body == nil {
		return gen.UpdateMyStaffProfile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "A request body is required.")}, nil
	}
	if len(req.Body.AdditionalProperties) > 0 {
		names := make([]string, 0, len(req.Body.AdditionalProperties))
		for k := range req.Body.AdditionalProperties {
			names = append(names, k)
		}
		sort.Strings(names)
		return gen.UpdateMyStaffProfile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("read_only_field",
			"Only "+strings.Join(profile.SelfEditFields, ", ")+" can be changed here; not "+strings.Join(names, ", ")+".")}, nil
	}
	c := profile.Change{PreferredName: req.Body.PreferredName, PersonalPhone: req.Body.PersonalPhone, PersonalEmail: req.Body.PersonalEmail, Address: req.Body.Address}
	if req.Body.EmergencyContacts != nil {
		list := make([]profile.Contact, len(*req.Body.EmergencyContacts))
		for i, ec := range *req.Body.EmergencyContacts {
			list[i] = profile.Contact{Name: ec.Name, Relation: ec.Relation, Phone: ec.Phone}
		}
		c.EmergencyContacts = &list
	}
	p, err := h.staffProfiles.Update(ctx, actorFrom(ctx), uid, c)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.UpdateMyStaffProfile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, profile.ErrNotFound):
		return gen.UpdateMyStaffProfile404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.UpdateMyStaffProfile200JSONResponse(toGenStaffProfile(p)), nil
}

// BeginMyStaffDocumentUpload implements POST /me/documents/upload.
func (h *Handler) BeginMyStaffDocumentUpload(ctx context.Context, req gen.BeginMyStaffDocumentUploadRequestObject) (gen.BeginMyStaffDocumentUploadResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.BeginMyStaffDocumentUpload401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	if req.Body == nil {
		return gen.BeginMyStaffDocumentUpload400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "contentType and sizeBytes are required")}, nil
	}
	u, err := h.files.BeginStaffDocument(ctx, actorFrom(ctx), uid, string(req.Body.ContentType), req.Body.SizeBytes)
	switch {
	case errors.Is(err, files.ErrStaffDocumentNotAllowed):
		return gen.BeginMyStaffDocumentUpload400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("not_allowed", err.Error())}, nil
	case errors.Is(err, files.ErrNotFound):
		return gen.BeginMyStaffDocumentUpload404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.BeginMyStaffDocumentUpload201JSONResponse{FileId: mustUUID(u.FileID), UploadUrl: u.URL, Headers: u.Headers, ExpiresAt: u.ExpiresAt}, nil
}

// AddMyStaffDocument implements POST /me/documents.
func (h *Handler) AddMyStaffDocument(ctx context.Context, req gen.AddMyStaffDocumentRequestObject) (gen.AddMyStaffDocumentResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.AddMyStaffDocument401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	if req.Body == nil {
		return gen.AddMyStaffDocument400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "fileId and title are required")}, nil
	}
	d, err := h.files.AddStaffDocument(ctx, actorFrom(ctx), uid, req.Body.FileId.String(), req.Body.Title)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.AddMyStaffDocument400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, files.ErrBadStaffDocument):
		return gen.AddMyStaffDocument400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("bad_upload", err.Error())}, nil
	case errors.Is(err, files.ErrNotFound):
		return gen.AddMyStaffDocument404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.AddMyStaffDocument201JSONResponse(toGenStaffDocument(d)), nil
}

// ListMyStaffDocuments implements GET /me/documents.
func (h *Handler) ListMyStaffDocuments(ctx context.Context, _ gen.ListMyStaffDocumentsRequestObject) (gen.ListMyStaffDocumentsResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.ListMyStaffDocuments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	list, err := h.files.ListStaffDocuments(ctx, actorFrom(ctx), uid)
	switch {
	case errors.Is(err, files.ErrNotFound):
		return gen.ListMyStaffDocuments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.ListMyStaffDocuments200JSONResponse(toGenStaffDocuments(list)), nil
}

// GetMyStaffDocumentDownload implements GET /me/documents/{documentId}/download.
func (h *Handler) GetMyStaffDocumentDownload(ctx context.Context, req gen.GetMyStaffDocumentDownloadRequestObject) (gen.GetMyStaffDocumentDownloadResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyStaffDocumentDownload401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	d, err := h.files.StaffDocumentLink(ctx, actorFrom(ctx), uid, req.DocumentId.String())
	switch {
	case errors.Is(err, files.ErrNotFound):
		return gen.GetMyStaffDocumentDownload404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetMyStaffDocumentDownload200JSONResponse(toGenDocumentLink(d)), nil
}

// DeleteMyStaffDocument implements DELETE /me/documents/{documentId}.
func (h *Handler) DeleteMyStaffDocument(ctx context.Context, req gen.DeleteMyStaffDocumentRequestObject) (gen.DeleteMyStaffDocumentResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.DeleteMyStaffDocument401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: stfUnauthenticated()}, nil
	}
	err := h.files.DeleteStaffDocument(ctx, actorFrom(ctx), uid, req.DocumentId.String())
	switch {
	case errors.Is(err, files.ErrNotFound):
		return gen.DeleteMyStaffDocument404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.DeleteMyStaffDocument204Response{}, nil
}

// ListUserStaffDocuments implements GET /users/{userId}/documents (admin read, audited).
func (h *Handler) ListUserStaffDocuments(ctx context.Context, req gen.ListUserStaffDocumentsRequestObject) (gen.ListUserStaffDocumentsResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	list, err := h.files.ListStaffDocuments(ctx, actorFrom(ctx), req.UserId.String())
	switch {
	case errors.Is(err, files.ErrNotFound):
		return gen.ListUserStaffDocuments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.ListUserStaffDocuments200JSONResponse(toGenStaffDocuments(list)), nil
}

// GetUserStaffDocumentDownload implements GET /users/{userId}/documents/{documentId}/download (admin read, audited).
func (h *Handler) GetUserStaffDocumentDownload(ctx context.Context, req gen.GetUserStaffDocumentDownloadRequestObject) (gen.GetUserStaffDocumentDownloadResponseObject, error) {
	if h.files == nil {
		return nil, errStorageNotConfigured
	}
	d, err := h.files.StaffDocumentLink(ctx, actorFrom(ctx), req.UserId.String(), req.DocumentId.String())
	switch {
	case errors.Is(err, files.ErrNotFound):
		return gen.GetUserStaffDocumentDownload404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetUserStaffDocumentDownload200JSONResponse(toGenDocumentLink(d)), nil
}
