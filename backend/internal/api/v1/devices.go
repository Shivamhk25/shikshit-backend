package apiv1

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/dev/devices"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// DeviceService is what the /devices operations need (devices.Service satisfies it).
type DeviceService interface {
	List(ctx context.Context, q crud.ListQuery, f devices.Filter, r devices.Rights) (crud.Page[devices.Device], error)
	Get(ctx context.Context, id string, r devices.Rights) (devices.Device, error)
	Create(ctx context.Context, a audit.Actor, in devices.Input, r devices.Rights) (devices.Device, string, error)
	Update(ctx context.Context, a audit.Actor, id string, p devices.Patch, r devices.Rights) (devices.Device, error)
	Delete(ctx context.Context, a audit.Actor, id string, r devices.Rights) error
	RotateKey(ctx context.Context, a audit.Actor, id string, r devices.Rights) (devices.Device, string, error)
}

// WithDevices enables the /devices operations.
func WithDevices(s DeviceService) Option {
	return func(h *Handler) { h.devices = s }
}

func init() {
	// The console permission opens each operation; the per-class permissions are checked by the handler (deviceRights).
	for op, perm := range map[string]string{
		"ListDevices": "dev.device_management.view", "GetDevice": "dev.device_management.view",
		"CreateDevice": "dev.device_management.edit", "UpdateDevice": "dev.device_management.edit",
		"RotateDeviceKey": "dev.device_management.edit", "DeleteDevice": "dev.device_management.delete",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "dev"}
	}
}

// deviceRights reads which device classes the caller may view and manage. The operation's own permission
// (dev.device_management.*) opens the console; the per-class permissions dev.devices_<class>.view and .manage decide
// which classes it shows and changes.
func deviceRights(ctx context.Context) devices.Rights {
	var r devices.Rights
	a, ok := AccessFrom(ctx)
	if !ok {
		return r
	}
	for _, c := range devices.Classes {
		if a.Effective.Can("dev.devices_" + c + ".manage") {
			r.Manage = append(r.Manage, c)
		}
		if a.Effective.Can("dev.devices_" + c + ".view") {
			r.View = append(r.View, c)
		}
	}
	return r
}

func toGenDevice(d devices.Device) gen.Device {
	return gen.Device{
		Id: mustUUID(d.ID), DeviceClass: gen.DeviceClass(d.DeviceClass), Vendor: d.Vendor, Model: d.Model, Serial: d.Serial, Name: d.Name,
		Location: d.Location, Status: gen.DeviceStatus(d.Status), Health: gen.DeviceHealth(devices.Health(d.LastSeenAt, time.Now())),
		LastSeenAt: d.LastSeenAt, KeyPrefix: d.KeyPrefix, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

func deviceProblem(status int, code, detail string) gen.Problem {
	return problemBody(status, code, detail)
}

const deviceClassForbidden = "You do not have permission for this kind of device."

// ListDevices implements GET /devices.
func (h *Handler) ListDevices(ctx context.Context, req gen.ListDevicesRequestObject) (gen.ListDevicesResponseObject, error) {
	if h.devices == nil {
		return nil, errNotConfigured
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, devices.SortKeys, devices.DefaultSort)
	var f devices.Filter
	if req.Params.DeviceClass != nil {
		f.DeviceClass = string(*req.Params.DeviceClass)
		oneOf(&qerr, "deviceClass", f.DeviceClass, devices.Classes...)
	}
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
		oneOf(&qerr, "status", f.Status, devices.Statuses...)
	}
	if len(qerr) > 0 {
		return gen.ListDevices400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(qerr))}, nil
	}
	p, err := h.devices.List(ctx, q, f, deviceRights(ctx))
	if err != nil {
		return nil, err
	}
	out := gen.DevicePage{Items: make([]gen.Device, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenDevice(it)
	}
	return gen.ListDevices200JSONResponse(out), nil
}

// GetDevice implements GET /devices/{deviceId}.
func (h *Handler) GetDevice(ctx context.Context, req gen.GetDeviceRequestObject) (gen.GetDeviceResponseObject, error) {
	if h.devices == nil {
		return nil, errNotConfigured
	}
	d, err := h.devices.Get(ctx, req.DeviceId.String(), deviceRights(ctx))
	if errors.Is(err, devices.ErrNotFound) {
		return gen.GetDevice404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(deviceProblem(http.StatusNotFound, "not_found", ""))}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetDevice200JSONResponse(toGenDevice(d)), nil
}

// CreateDevice implements POST /devices.
func (h *Handler) CreateDevice(ctx context.Context, req gen.CreateDeviceRequestObject) (gen.CreateDeviceResponseObject, error) {
	if h.devices == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.CreateDevice400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(deviceProblem(http.StatusBadRequest, "validation_failed", "A request body is required."))}, nil
	}
	b := req.Body
	in := devices.Input{DeviceClass: string(b.DeviceClass), Vendor: b.Vendor, Model: b.Model, Serial: b.Serial, Name: b.Name, Location: b.Location}
	if b.Status != nil {
		in.Status = string(*b.Status)
	}
	d, key, err := h.devices.Create(ctx, actorFrom(ctx), in, deviceRights(ctx))
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.CreateDevice400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, devices.ErrClassNotAllowed):
		return gen.CreateDevice403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(deviceProblem(http.StatusForbidden, "permission_denied", deviceClassForbidden))}, nil
	case errors.Is(err, devices.ErrDuplicateSerial):
		return gen.CreateDevice409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(deviceProblem(http.StatusConflict, "duplicate_serial", "A device with this serial number is already registered."))}, nil
	case err != nil:
		return nil, err
	}
	return gen.CreateDevice201JSONResponse(gen.DeviceWithKey{Device: toGenDevice(d), ApiKey: key}), nil
}

// UpdateDevice implements PATCH /devices/{deviceId}.
func (h *Handler) UpdateDevice(ctx context.Context, req gen.UpdateDeviceRequestObject) (gen.UpdateDeviceResponseObject, error) {
	if h.devices == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return gen.UpdateDevice400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(deviceProblem(http.StatusBadRequest, "validation_failed", "A request body is required."))}, nil
	}
	b := req.Body
	p := devices.Patch{Vendor: b.Vendor, Model: b.Model, Name: b.Name, Location: b.Location}
	if b.Status != nil {
		s := string(*b.Status)
		p.Status = &s
	}
	d, err := h.devices.Update(ctx, actorFrom(ctx), req.DeviceId.String(), p, deviceRights(ctx))
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.UpdateDevice400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, devices.ErrNotFound):
		return gen.UpdateDevice404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(deviceProblem(http.StatusNotFound, "not_found", ""))}, nil
	case errors.Is(err, devices.ErrClassNotAllowed):
		return gen.UpdateDevice403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(deviceProblem(http.StatusForbidden, "permission_denied", deviceClassForbidden))}, nil
	case err != nil:
		return nil, err
	}
	return gen.UpdateDevice200JSONResponse(toGenDevice(d)), nil
}

// DeleteDevice implements DELETE /devices/{deviceId}.
func (h *Handler) DeleteDevice(ctx context.Context, req gen.DeleteDeviceRequestObject) (gen.DeleteDeviceResponseObject, error) {
	if h.devices == nil {
		return nil, errNotConfigured
	}
	err := h.devices.Delete(ctx, actorFrom(ctx), req.DeviceId.String(), deviceRights(ctx))
	switch {
	case errors.Is(err, devices.ErrNotFound):
		return gen.DeleteDevice404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(deviceProblem(http.StatusNotFound, "not_found", ""))}, nil
	case errors.Is(err, devices.ErrClassNotAllowed):
		return gen.DeleteDevice403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(deviceProblem(http.StatusForbidden, "permission_denied", deviceClassForbidden))}, nil
	case err != nil:
		return nil, err
	}
	return gen.DeleteDevice204Response{}, nil
}

// RotateDeviceKey implements POST /devices/{deviceId}/rotate-key.
func (h *Handler) RotateDeviceKey(ctx context.Context, req gen.RotateDeviceKeyRequestObject) (gen.RotateDeviceKeyResponseObject, error) {
	if h.devices == nil {
		return nil, errNotConfigured
	}
	d, key, err := h.devices.RotateKey(ctx, actorFrom(ctx), req.DeviceId.String(), deviceRights(ctx))
	switch {
	case errors.Is(err, devices.ErrNotFound):
		return gen.RotateDeviceKey404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(deviceProblem(http.StatusNotFound, "not_found", ""))}, nil
	case errors.Is(err, devices.ErrClassNotAllowed):
		return gen.RotateDeviceKey403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(deviceProblem(http.StatusForbidden, "permission_denied", deviceClassForbidden))}, nil
	case err != nil:
		return nil, err
	}
	return gen.RotateDeviceKey200JSONResponse(gen.DeviceWithKey{Device: toGenDevice(d), ApiKey: key}), nil
}
