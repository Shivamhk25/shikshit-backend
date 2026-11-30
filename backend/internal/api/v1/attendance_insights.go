package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/att/attinsights"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// AttendanceInsightsService is what the attendance insights operation needs (attinsights.Service satisfies it).
type AttendanceInsightsService interface {
	Get(ctx context.Context, q attinsights.Query) (attinsights.Result, error)
}

// WithAttendanceInsights enables GET /attendance-insights.
func WithAttendanceInsights(s AttendanceInsightsService) Option {
	return func(h *Handler) { h.attendanceInsights = s }
}

func init() {
	operationAccess["GetAttendanceInsights"] = struct{ Permission, Module string }{"att.attendance_insights.view", "att"}
}

type insightsFail gen.Problem

func (f insightsFail) VisitGetAttendanceInsightsResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}

func genCounts(c attinsights.Counts) gen.InsightCounts {
	return gen.InsightCounts{Present: c.Present, Absent: c.Absent, Late: c.Late, Excused: c.Excused, HalfDay: c.HalfDay, Holiday: c.Holiday, Total: c.Total}
}

func genInsightStudent(s attinsights.Student, absentee bool) gen.InsightStudent {
	out := gen.InsightStudent{StudentId: mustUUID(s.StudentID), Name: s.Name, RegistrationCode: s.RegistrationCode, ClassName: s.ClassName, SectionName: s.SectionName}
	if absentee {
		out.StatusName = &s.StatusName
	} else {
		rate, days := float32(s.Rate), s.Days
		out.Rate, out.Days = &rate, &days
	}
	return out
}

func rate32(p *float64) *float32 {
	if p == nil {
		return nil
	}
	v := float32(*p)
	return &v
}

// GetAttendanceInsights implements GET /attendance-insights.
func (h *Handler) GetAttendanceInsights(ctx context.Context, req gen.GetAttendanceInsightsRequestObject) (gen.GetAttendanceInsightsResponseObject, error) {
	if h.attendanceInsights == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q := attinsights.Query{YearID: p.YearId.String(), From: p.From.Format("2006-01-02"), To: p.To.Format("2006-01-02")}
	if p.ClassId != nil {
		q.ClassID = p.ClassId.String()
	}
	if p.SectionId != nil {
		q.SectionID = p.SectionId.String()
	}
	if p.Threshold != nil {
		q.Threshold = *p.Threshold
		if q.Threshold == 0 {
			q.Threshold = -1 // sent as 0: refused, not read as "use the default"
		}
	}
	r, err := h.attendanceInsights.Get(ctx, q)
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return insightsFail(validationProblem(fe)), nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.AttendanceInsights{From: apiDate(r.From), To: apiDate(r.To), Threshold: r.Threshold, Registers: r.Registers, Counts: genCounts(r.Counts), Rate: rate32(r.Counts.Rate()),
		Trend: make([]gen.InsightDay, len(r.Trend)), Absentees: make([]gen.InsightStudent, len(r.Absentees)), Defaulters: make([]gen.InsightStudent, len(r.Defaulters))}
	for i, d := range r.Trend {
		out.Trend[i] = gen.InsightDay{Date: apiDate(d.Date), Counts: genCounts(d.Counts), Rate: rate32(d.Counts.Rate())}
	}
	for i, s := range r.Absentees {
		out.Absentees[i] = genInsightStudent(s, true)
	}
	for i, s := range r.Defaulters {
		out.Defaulters[i] = genInsightStudent(s, false)
	}
	return gen.GetAttendanceInsights200JSONResponse(out), nil
}
