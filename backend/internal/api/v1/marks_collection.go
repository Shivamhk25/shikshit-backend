package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/exm/marksheets"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// MarksCollectionService is what the marks collection operations need (marksheets.Service satisfies it).
type MarksCollectionService interface {
	Get(ctx context.Context, actor audit.Actor, examinationID string, r marksheets.Rights) (marksheets.Sheet, error)
	Save(ctx context.Context, actor audit.Actor, in marksheets.SaveInput) (marksheets.Result, error)
}

// WithMarksCollection enables the /marks-collection operations.
func WithMarksCollection(s MarksCollectionService) Option {
	return func(h *Handler) { h.marksCollection = s }
}

func init() {
	operationAccess["GetMarksCollection"] = struct{ Permission, Module string }{"exm.marks_collection.view", "exm"}
	operationAccess["SaveMarksCollection"] = struct{ Permission, Module string }{"exm.marks_collection.create", "exm"}
}

// marksFail is the error answer of the marks collection operations.
type marksFail gen.Problem

func (f marksFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f marksFail) VisitGetMarksCollectionResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f marksFail) VisitSaveMarksCollectionResponse(w http.ResponseWriter) error { return f.write(w) }

func failMarks(err error) (marksFail, bool) {
	var fe crud.FieldErrors
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return marksFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return marksFail(validationProblem(fe)), true
	case errors.Is(err, marksheets.ErrLocked):
		return marksFail(problemBody(http.StatusConflict, "locked", "These marks are already submitted or approved and can no longer be changed here.")), true
	}
	return marksFail{}, false
}

// GetMarksCollection implements GET /marks-collection.
func (h *Handler) GetMarksCollection(ctx context.Context, req gen.GetMarksCollectionRequestObject) (gen.GetMarksCollectionResponseObject, error) {
	if h.marksCollection == nil {
		return nil, errNotConfigured
	}
	rights := marksheets.Rights{}
	if a, ok := AccessFrom(ctx); ok {
		rights.Create = a.Effective.Can("exm.marks_collection.create")
	}
	sh, err := h.marksCollection.Get(ctx, actorFrom(ctx), req.Params.ExaminationId.String(), rights)
	if f, ok := failMarks(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	e := sh.Examination
	out := gen.MarksSheet{Editable: sh.Editable, Students: make([]gen.MarksStudent, len(sh.Students)),
		Examination: gen.MarksExamination{Id: mustUUID(e.ID), Title: e.Title, ExamDate: apiDate(e.ExamDate), ClassName: e.ClassName,
			SectionName: e.SectionName, SubjectName: e.SubjectName, MaxMarks: e.MaxMarks, PassingMarks: e.PassingMarks, GradeScaleCode: e.GradeScaleCode}}
	for i, s := range sh.Students {
		m := gen.MarksStudent{StudentId: mustUUID(s.StudentID), Name: s.Name, RegistrationCode: s.RegistrationCode, RollNumber: s.RollNumber,
			Marks: s.Marks, Percent: s.Percent, Grade: s.Grade, GradePoint: s.GradePoint}
		if s.Status != nil {
			v := gen.MarksStudentStatus(*s.Status)
			m.Status = &v
		}
		if s.State != nil {
			v := gen.MarksStudentState(*s.State)
			m.State = &v
		}
		out.Students[i] = m
	}
	return gen.GetMarksCollection200JSONResponse(out), nil
}

// SaveMarksCollection implements PUT /marks-collection.
func (h *Handler) SaveMarksCollection(ctx context.Context, req gen.SaveMarksCollectionRequestObject) (gen.SaveMarksCollectionResponseObject, error) {
	if h.marksCollection == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return marksFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	in := marksheets.SaveInput{ExaminationID: req.Body.ExaminationId.String()}
	for _, r := range req.Body.Rows {
		in.Rows = append(in.Rows, marksheets.Row{StudentID: r.StudentId.String(), Status: string(r.Status), Marks: r.Marks})
	}
	res, err := h.marksCollection.Save(ctx, actorFrom(ctx), in)
	if f, ok := failMarks(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SaveMarksCollection200JSONResponse(gen.MarksSaveResult{Created: res.Created, Updated: res.Updated, Unchanged: res.Unchanged}), nil
}
