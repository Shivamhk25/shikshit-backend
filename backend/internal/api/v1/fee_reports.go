package apiv1

import (
	"context"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// Fee collection register (FEE-17) and fee insights (FEE-07): written by hand, read-only, from one ledger. Due and
// outstanding include late fees accrued on asOf (default today) and not yet paid.

// FeeReportService is what the register and insights operations need (feecollection.Service satisfies it).
type FeeReportService interface {
	Register(ctx context.Context, q crud.ListQuery, f feecollection.RegisterFilter) (feecollection.RegisterPage, error)
	FeeDashboard(ctx context.Context, yearID, classID, asOf string) (feecollection.Dashboard, error)
	FeeTrend(ctx context.Context, yearID, classID string) (string, string, []feecollection.Month, error)
}

// WithFeeReports enables the register and insights operations.
func WithFeeReports(s FeeReportService) Option {
	return func(h *Handler) { h.feeReports = s }
}

func init() {
	for op, perm := range map[string]string{
		"GetFeeCollectionRegister": "fee.student_fee_collection_register.view",
		"GetFeeInsightsDashboard":  "fee.fee_insights.view", "GetFeeInsightsTrend": "fee.fee_insights.view",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "fee"}
	}
}

func (f feeFail) VisitGetFeeCollectionRegisterResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f feeFail) VisitGetFeeInsightsDashboardResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitGetFeeInsightsTrendResponse(w http.ResponseWriter) error     { return f.write(w) }

// GetFeeCollectionRegister implements GET /fee-collection-register.
func (h *Handler) GetFeeCollectionRegister(ctx context.Context, req gen.GetFeeCollectionRegisterRequestObject) (gen.GetFeeCollectionRegisterResponseObject, error) {
	if h.feeReports == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, feecollection.RegisterSortKeys, feecollection.RegisterDefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	f := feecollection.RegisterFilter{ScheduleID: p.ScheduleId.String(), ClassID: derefString(uuidStrPtr(p.ClassId)), SectionID: derefString(uuidStrPtr(p.SectionId)), Status: strOf(p.Status), AsOf: derefString(dateStrPtr(p.AsOf))}
	page, err := h.feeReports.Register(ctx, q, f)
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	t := page.Totals
	out := gen.FeeRegisterPage{Items: make([]gen.FeeRegisterRow, len(page.Items)), Page: gen.PageInfo{Number: page.Page.Page, Size: page.Size, Total: page.Total},
		Totals:       gen.FeeRegisterTotals{Students: t.Students, Billed: t.Billed, Concession: t.Concession, Net: t.Net, Paid: t.Paid, LateFee: t.LateFee, Due: t.Due},
		ScheduleName: page.ScheduleName, DueDate: apiDate(page.DueDate), YearName: page.YearName, Currency: "INR"}
	for i, r := range page.Items {
		out.Items[i] = gen.FeeRegisterRow{StudentId: mustUUID(r.StudentID), StudentName: r.StudentName, RegistrationCode: r.RegistrationCode, ClassName: r.ClassName,
			SectionName: r.SectionName, RollNumber: r.RollNumber, Billed: r.Billed, Concession: r.Concession, Net: r.Net, Paid: r.Paid, LateFee: r.LateFee, Due: r.Due,
			Status: gen.FeeRegisterRowStatus(r.Status)}
	}
	return gen.GetFeeCollectionRegister200JSONResponse(out), nil
}

func genFigures(f feecollection.Figures) gen.FeeFigures {
	return gen.FeeFigures{Billed: f.Billed, Concession: f.Concession, Net: f.Net, Collected: f.Collected, LateFeeDue: f.LateFeeDue, Outstanding: f.Outstanding}
}

func genSlices(in []feecollection.Slice) []gen.FeeSlice {
	out := make([]gen.FeeSlice, len(in))
	for i, s := range in {
		out[i] = gen.FeeSlice{Id: mustUUID(s.ID), Name: s.Name, DueDate: apiDatePtr(s.DueDate), Figures: genFigures(s.Figures)}
	}
	return out
}

// GetFeeInsightsDashboard implements GET /fee-insights/dashboard.
func (h *Handler) GetFeeInsightsDashboard(ctx context.Context, req gen.GetFeeInsightsDashboardRequestObject) (gen.GetFeeInsightsDashboardResponseObject, error) {
	if h.feeReports == nil {
		return nil, errNotConfigured
	}
	d, err := h.feeReports.FeeDashboard(ctx, derefString(uuidStrPtr(req.Params.YearId)), derefString(uuidStrPtr(req.Params.ClassId)), derefString(dateStrPtr(req.Params.AsOf)))
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetFeeInsightsDashboard200JSONResponse(gen.FeeDashboard{YearId: mustUUID(d.YearID), YearName: d.YearName, Figures: genFigures(d.Figures), Penalty: d.Penalty,
		Refunded: d.Refunded, EfficiencyBp: d.EfficiencyBp, Currency: "INR", ByClass: genSlices(d.ByClass), BySchedule: genSlices(d.BySchedule)}), nil
}

// GetFeeInsightsTrend implements GET /fee-insights/trend.
func (h *Handler) GetFeeInsightsTrend(ctx context.Context, req gen.GetFeeInsightsTrendRequestObject) (gen.GetFeeInsightsTrendResponseObject, error) {
	if h.feeReports == nil {
		return nil, errNotConfigured
	}
	id, name, months, err := h.feeReports.FeeTrend(ctx, derefString(uuidStrPtr(req.Params.YearId)), derefString(uuidStrPtr(req.Params.ClassId)))
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeeTrend{YearId: mustUUID(id), YearName: name, Currency: "INR", Months: make([]gen.FeeTrendMonth, len(months))}
	for i, m := range months {
		out.Months[i] = gen.FeeTrendMonth{Month: m.Month, Collected: m.Collected, Refunded: m.Refunded}
	}
	return gen.GetFeeInsightsTrend200JSONResponse(out), nil
}
