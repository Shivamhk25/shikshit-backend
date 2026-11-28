package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/att/capture"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// CaptureAttendanceService is what the capture attendance operations need (capture.Service satisfies it).
type CaptureAttendanceService interface {
	Get(ctx context.Context, actor audit.Actor, yearID, classID, sectionID, date string) (capture.Sheet, error)
	Save(ctx context.Context, actor audit.Actor, in capture.SaveInput) (capture.Result, error)
}

// WithCaptureAttendance enables the /capture-attendance operations.
func WithCaptureAttendance(s CaptureAttendanceService) Option {
	return func(h *Handler) { h.captureAttendance = s }
}

func init() {
	operationAccess["GetCaptureAttendance"] = struct{ Permission, Module string }{"att.capture_attendance.view", "att"}
	operationAccess["SaveCaptureAttendance"] = struct{ Permission, Module string }{"att.capture_attendance.create", "att"}
}

// captureFail is the error answer of the capture operations.
type captureFail gen.Problem

func (f captureFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f captureFail) VisitGetCaptureAttendanceResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f captureFail) VisitSaveCaptureAttendanceResponse(w http.ResponseWriter) error {
	return f.write(w)
}

func failCapture(err error) (captureFail, bool) {
	var fe crud.FieldErrors
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return captureFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return captureFail(validationProblem(fe)), true
	}
	return captureFail{}, false
}

// GetCaptureAttendance implements GET /capture-attendance.
func (h *Handler) GetCaptureAttendance(ctx context.Context, req gen.GetCaptureAttendanceRequestObject) (gen.GetCaptureAttendanceResponseObject, error) {
	if h.captureAttendance == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	sh, err := h.captureAttendance.Get(ctx, actorFrom(ctx), p.YearId.String(), p.ClassId.String(), p.SectionId.String(), p.Date.Format("2006-01-02"))
	if f, ok := failCapture(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	named := func(r capture.Ref) gen.CaptureNamed { return gen.CaptureNamed{Id: mustUUID(r.ID), Name: r.Name} }
	out := gen.CaptureAttendance{Year: named(sh.Year), Class: named(sh.Class), Section: named(sh.Section), Date: apiDate(sh.Date),
		Statuses: make([]gen.CaptureStatus, len(sh.Statuses)), Students: make([]gen.CaptureStudent, len(sh.Students))}
	if sh.Register != nil {
		out.Register = &gen.CaptureRegister{Id: mustUUID(sh.Register.ID), Code: sh.Register.Code}
	}
	for i, s := range sh.Statuses {
		out.Statuses[i] = gen.CaptureStatus{Id: mustUUID(s.ID), Code: s.Code, Name: s.Name, Category: gen.CaptureStatusCategory(s.Category), Color: s.Color, IsDefault: s.IsDefault}
	}
	for i, s := range sh.Students {
		out.Students[i] = gen.CaptureStudent{StudentId: mustUUID(s.StudentID), Name: s.Name, RegistrationCode: s.RegistrationCode, RollNumber: s.RollNumber,
			StatusId: uuidPtr(s.StatusID), Marked: s.Marked, EarlyCheckout: s.EarlyCheckout, Note: s.Note}
	}
	return gen.GetCaptureAttendance200JSONResponse(out), nil
}

// SaveCaptureAttendance implements PUT /capture-attendance.
func (h *Handler) SaveCaptureAttendance(ctx context.Context, req gen.SaveCaptureAttendanceRequestObject) (gen.SaveCaptureAttendanceResponseObject, error) {
	if h.captureAttendance == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return captureFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	b := req.Body
	in := capture.SaveInput{YearID: b.YearId.String(), ClassID: b.ClassId.String(), SectionID: b.SectionId.String(), Date: b.Date.Format("2006-01-02")}
	for _, r := range b.Rows {
		row := capture.Row{StudentID: r.StudentId.String(), StatusID: r.StatusId.String(), Note: r.Note}
		if r.EarlyCheckout != nil {
			row.EarlyCheckout = *r.EarlyCheckout
		}
		in.Rows = append(in.Rows, row)
	}
	res, err := h.captureAttendance.Save(ctx, actorFrom(ctx), in)
	if f, ok := failCapture(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SaveCaptureAttendance200JSONResponse(gen.CaptureAttendanceResult{RegisterId: mustUUID(res.RegisterID), RegisterCode: res.RegisterCode,
		Created: res.Created, Updated: res.Updated, Unchanged: res.Unchanged}), nil
}
