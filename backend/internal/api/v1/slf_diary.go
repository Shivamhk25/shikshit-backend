package apiv1

// The family's view of the daily diary (SLF-04, diary half): written by hand, with the same child rule as the other
// self-service reads (stuscope.SelfOrChildOfAccount in the service; any other student answers 404).

import (
	"context"
	"errors"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// MyDiaryService is what GET /me/diary needs (selfservice.Service satisfies it).
type MyDiaryService interface {
	Diary(ctx context.Context, a audit.Actor, userID, studentID, weekOf string) (selfservice.DiaryWeek, error)
}

// WithMyDiary enables GET /me/diary. Without it the operation answers 501.
func WithMyDiary(s MyDiaryService) Option { return func(h *Handler) { h.myDiary = s } }

// GetMyDiary implements GET /me/diary (SLF-04).
func (h *Handler) GetMyDiary(ctx context.Context, req gen.GetMyDiaryRequestObject) (gen.GetMyDiaryResponseObject, error) {
	if h.myDiary == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return gen.GetMyDiary401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	weekOf := ""
	if req.Params.WeekOf != nil {
		weekOf = domainDate(*req.Params.WeekOf)
	}
	w, err := h.myDiary.Diary(ctx, actorFrom(ctx), uid, req.Params.StudentId, weekOf)
	var fe crud.FieldErrors
	switch {
	case errors.As(err, &fe):
		return gen.GetMyDiary400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	case errors.Is(err, selfservice.ErrNotFound):
		return gen.GetMyDiary404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	out := gen.MyDiaryWeek{WeekOf: openapi_types.Date{Time: w.WeekOf}, Days: make([]gen.MyDiaryDay, len(w.Days))}
	for i, d := range w.Days {
		day := gen.MyDiaryDay{Date: openapi_types.Date{Time: d.Date}, Entries: make([]gen.MyDiaryEntry, len(d.Entries))}
		for j, e := range d.Entries {
			it := gen.MyDiaryEntry{Id: mustUUID(e.ID), SubjectName: e.SubjectName, Period: e.Period, Taught: e.Taught,
				Homework: e.Homework, FamilyNote: e.FamilyNote, TeacherName: e.TeacherName}
			if e.HomeworkDue != nil {
				it.HomeworkDue = &openapi_types.Date{Time: *e.HomeworkDue}
			}
			day.Entries[j] = it
		}
		out.Days[i] = day
	}
	return gen.GetMyDiary200JSONResponse(out), nil
}
