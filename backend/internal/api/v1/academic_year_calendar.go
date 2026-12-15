package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcalendar"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// YearCalendarService is what the calendar overview needs (yearcalendar.Service satisfies it).
type YearCalendarService interface {
	Get(ctx context.Context, q yearcalendar.Query) (yearcalendar.Result, error)
}

// WithYearCalendar enables GET /academic-year-calendar/overview.
func WithYearCalendar(s YearCalendarService) Option { return func(h *Handler) { h.yearCalendar = s } }

func init() {
	operationAccess["GetAcademicYearCalendarOverview"] = struct{ Permission, Module string }{"aca.academic_year_calendar.view", "aca"}
}

type yearCalendarFail gen.Problem

func (f yearCalendarFail) VisitGetAcademicYearCalendarOverviewResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}

// GetAcademicYearCalendarOverview implements GET /academic-year-calendar/overview.
func (h *Handler) GetAcademicYearCalendarOverview(ctx context.Context, req gen.GetAcademicYearCalendarOverviewRequestObject) (gen.GetAcademicYearCalendarOverviewResponseObject, error) {
	if h.yearCalendar == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q := yearcalendar.Query{YearID: p.YearId.String()}
	if p.Month != nil {
		q.Month = *p.Month
	}
	if p.Kind != nil {
		q.Kind = string(*p.Kind)
	}
	if p.Page != nil {
		if q.Page = *p.Page; q.Page == 0 {
			q.Page = -1 // an explicit 0 is invalid, not "not given"
		}
	}
	if p.PageSize != nil {
		if q.Size = *p.PageSize; q.Size == 0 {
			q.Size = -1
		}
	}
	r, err := h.yearCalendar.Get(ctx, q)
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return yearCalendarFail(validationProblem(fe)), nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.AcademicYearCalendar{YearId: p.YearId, YearName: r.YearName, StartDate: apiDate(r.YearStart), EndDate: apiDate(r.YearEnd),
		From: apiDate(r.From), To: apiDate(r.To),
		Counts: gen.CalendarEntryCounts{Terms: r.Counts.Terms, Holidays: r.Counts.Holidays, Events: r.Counts.Events, Exams: r.Counts.Exams},
		Items:  make([]gen.CalendarEntry, len(r.Items)), Page: gen.PageInfo{Number: r.Page, Size: r.Size, Total: r.Total}}
	for i, e := range r.Items {
		out.Items[i] = gen.CalendarEntry{Kind: gen.CalendarEntryKind(e.Kind), Id: mustUUID(e.ID), Title: e.Title, Subtype: e.Subtype, StartDate: apiDate(e.StartDate), EndDate: apiDate(e.EndDate)}
	}
	return gen.GetAcademicYearCalendarOverview200JSONResponse(out), nil
}
