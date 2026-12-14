package apiv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/problem"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/sad/announcements"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// AnnouncementService is what SAD-08 needs (announcements.Service satisfies it).
type AnnouncementService interface {
	List(ctx context.Context) ([]announcements.Announcement, error)
	Create(ctx context.Context, a audit.Actor, in announcements.Input) (announcements.Announcement, error)
	Delete(ctx context.Context, a audit.Actor, id string) error
	State(ctx context.Context) (announcements.Maintenance, error)
	SetMaintenance(ctx context.Context, a audit.Actor, in announcements.MaintenanceInput) (announcements.Maintenance, error)
	ConfigFor(ctx context.Context, tenantID string) (announcements.Config, error)
}

// WithAnnouncements enables SAD-08: notices, /app-config and the maintenance gate on institute writes.
func WithAnnouncements(s AnnouncementService) Option { return func(h *Handler) { h.announce = s } }

func init() {
	for _, op := range []string{"ListAnnouncements", "CreateAnnouncement", "DeleteAnnouncement", "GetMaintenance", "SetMaintenance"} {
		platformOperations[op] = true
	}
	publicOperations["GetAppConfig"] = true
}

// maintenanceGate reports blocked=true once it has written the 503. It refuses an institute user's change while maintenance mode is on. Reads pass, and so do the public
// sign-in operations (they never reach this check). It fails closed: if the state cannot be read, the change is
// refused too. Platform operations never come here, so a Super Admin can always switch maintenance off.
func (h *Handler) maintenanceGate(c echo.Context) (blocked bool, err error) {
	if h.announce == nil {
		return false, nil
	}
	switch c.Request().Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false, nil
	}
	m, err := h.announce.State(c.Request().Context())
	if err != nil {
		c.Logger().Errorf("maintenance: state unreadable, change refused: %v", err)
		return true, maintenanceRefusal(c, announcements.Maintenance{Enabled: true})
	}
	if !m.Enabled {
		return false, nil
	}
	return true, maintenanceRefusal(c, m)
}

func maintenanceRefusal(c echo.Context, m announcements.Maintenance) error {
	detail := "Shikshit is in maintenance. You can still read, but nothing can be changed for now."
	if m.Message != "" {
		detail = m.Message
	}
	if m.ETA != nil {
		if wait := time.Until(*m.ETA); wait > 0 {
			c.Response().Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		}
		detail += fmt.Sprintf(" Expected back by %s.", m.ETA.UTC().Format("2 Jan 2006, 15:04 MST"))
	}
	return problem.Write(c, http.StatusServiceUnavailable, "maintenance_mode", detail)
}

func toGenAnnouncement(a announcements.Announcement) gen.Announcement {
	ids := make([]openapi_types.UUID, 0, len(a.InstituteIDs))
	for _, id := range a.InstituteIDs {
		ids = append(ids, mustUUID(id))
	}
	return gen.Announcement{Id: mustUUID(a.ID), Title: a.Title, Body: a.Body, Severity: gen.AnnouncementSeverity(a.Severity), InstituteIds: ids, StartsAt: a.StartsAt, EndsAt: a.EndsAt, CreatedAt: a.CreatedAt}
}

func toGenMaintenance(m announcements.Maintenance) gen.Maintenance {
	return gen.Maintenance{Enabled: m.Enabled, Message: m.Message, Eta: m.ETA, UpdatedAt: m.UpdatedAt}
}

// ListAnnouncements implements GET /platform/announcements.
func (h *Handler) ListAnnouncements(ctx context.Context, _ gen.ListAnnouncementsRequestObject) (gen.ListAnnouncementsResponseObject, error) {
	if h.announce == nil {
		return nil, errNotConfigured
	}
	list, err := h.announce.List(ctx)
	if err != nil {
		return nil, err
	}
	out := gen.ListAnnouncements200JSONResponse{Items: make([]gen.Announcement, len(list))}
	for i, a := range list {
		out.Items[i] = toGenAnnouncement(a)
	}
	return out, nil
}

// CreateAnnouncement implements POST /platform/announcements.
func (h *Handler) CreateAnnouncement(ctx context.Context, req gen.CreateAnnouncementRequestObject) (gen.CreateAnnouncementResponseObject, error) {
	if h.announce == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.CreateAnnouncement400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "A request body is required.")}, nil
	}
	b := req.Body
	in := announcements.Input{Title: b.Title, Body: b.Body, EndsAt: b.EndsAt}
	if b.Severity != nil {
		in.Severity = string(*b.Severity)
	}
	if b.StartsAt != nil {
		in.StartsAt = *b.StartsAt
	}
	if b.InstituteIds != nil {
		for _, id := range *b.InstituteIds {
			in.InstituteIDs = append(in.InstituteIDs, uuid.UUID(id).String())
		}
	}
	a, err := h.announce.Create(ctx, platformActor(ctx), in)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.CreateAnnouncement400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badRequestFields(fe)}, nil
	case err != nil:
		return nil, err
	}
	return gen.CreateAnnouncement201JSONResponse(toGenAnnouncement(a)), nil
}

// DeleteAnnouncement implements DELETE /platform/announcements/{announcementId}.
func (h *Handler) DeleteAnnouncement(ctx context.Context, req gen.DeleteAnnouncementRequestObject) (gen.DeleteAnnouncementResponseObject, error) {
	if h.announce == nil {
		return nil, errNotConfigured
	}
	err := h.announce.Delete(ctx, platformActor(ctx), req.AnnouncementId.String())
	switch {
	case errors.Is(err, announcements.ErrNotFound):
		return gen.DeleteAnnouncement404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: instituteNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.DeleteAnnouncement204Response{}, nil
}

// GetMaintenance implements GET /platform/maintenance.
func (h *Handler) GetMaintenance(ctx context.Context, _ gen.GetMaintenanceRequestObject) (gen.GetMaintenanceResponseObject, error) {
	if h.announce == nil {
		return nil, errNotConfigured
	}
	m, err := h.announce.State(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetMaintenance200JSONResponse(toGenMaintenance(m)), nil
}

// SetMaintenance implements PUT /platform/maintenance.
func (h *Handler) SetMaintenance(ctx context.Context, req gen.SetMaintenanceRequestObject) (gen.SetMaintenanceResponseObject, error) {
	if h.announce == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.SetMaintenance400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: mfaBadRequest("validation_failed", "A request body is required.")}, nil
	}
	in := announcements.MaintenanceInput{Enabled: req.Body.Enabled, ETA: req.Body.Eta}
	if req.Body.Message != nil {
		in.Message = *req.Body.Message
	}
	m, err := h.announce.SetMaintenance(ctx, platformActor(ctx), in)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.SetMaintenance400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badRequestFields(fe)}, nil
	case err != nil:
		return nil, err
	}
	return gen.SetMaintenance200JSONResponse(toGenMaintenance(m)), nil
}

// GetAppConfig implements GET /app-config: public, for the institute at the request's address.
func (h *Handler) GetAppConfig(ctx context.Context, _ gen.GetAppConfigRequestObject) (gen.GetAppConfigResponseObject, error) {
	if h.announce == nil {
		return nil, errNotConfigured
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return gen.GetAppConfig503ApplicationProblemPlusJSONResponse(problemBody(http.StatusServiceUnavailable, "unavailable", "")), nil
	}
	cfg, err := h.announce.ConfigFor(ctx, t.ID)
	if err != nil {
		return gen.GetAppConfig503ApplicationProblemPlusJSONResponse(problemBody(http.StatusServiceUnavailable, "unavailable", "The configuration could not be read.")), nil
	}
	var out gen.AppConfig
	out.Maintenance.Enabled, out.Maintenance.Message, out.Maintenance.Eta = cfg.Maintenance.Enabled, cfg.Maintenance.Message, cfg.Maintenance.ETA
	out.Announcements = make([]struct {
		Body     string                             `json:"body"`
		EndsAt   time.Time                          `json:"endsAt"`
		Id       openapi_types.UUID                 `json:"id"`
		Severity gen.AppConfigAnnouncementsSeverity `json:"severity"`
		Title    string                             `json:"title"`
	}, 0, len(cfg.Announcements))
	for _, a := range cfg.Announcements {
		out.Announcements = append(out.Announcements, struct {
			Body     string                             `json:"body"`
			EndsAt   time.Time                          `json:"endsAt"`
			Id       openapi_types.UUID                 `json:"id"`
			Severity gen.AppConfigAnnouncementsSeverity `json:"severity"`
			Title    string                             `json:"title"`
		}{Body: a.Body, EndsAt: a.EndsAt, Id: mustUUID(a.ID), Severity: gen.AppConfigAnnouncementsSeverity(a.Severity), Title: a.Title})
	}
	return gen.GetAppConfig200JSONResponse(out), nil
}
