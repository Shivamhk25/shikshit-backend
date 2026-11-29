package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feelinks"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feeschedules"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/latefeerules"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// Fee schedules (FEE-13) and late fee rules (FEE-14): written by hand because each lists several fee types.

// FeeScheduleService is what the fee schedule operations need (feeschedules.Service satisfies it).
type FeeScheduleService interface {
	List(ctx context.Context, q crud.ListQuery, f feeschedules.Filter) (crud.Page[feeschedules.Schedule], error)
	Get(ctx context.Context, id string) (feeschedules.Schedule, error)
	Create(ctx context.Context, a audit.Actor, in feeschedules.Input) (feeschedules.Schedule, error)
	Update(ctx context.Context, a audit.Actor, id string, in feeschedules.Input) (feeschedules.Schedule, error)
	Delete(ctx context.Context, a audit.Actor, id string) error
}

// LateFeeRuleService is what the late fee rule operations need (latefeerules.Service satisfies it).
type LateFeeRuleService interface {
	List(ctx context.Context, q crud.ListQuery, f latefeerules.Filter) (crud.Page[latefeerules.Rule], error)
	Get(ctx context.Context, id string) (latefeerules.Rule, error)
	Create(ctx context.Context, a audit.Actor, in latefeerules.Input) (latefeerules.Rule, error)
	Update(ctx context.Context, a audit.Actor, id string, in latefeerules.Input) (latefeerules.Rule, error)
	Delete(ctx context.Context, a audit.Actor, id string) error
}

// WithFeeSchedules enables the /fee-schedules operations.
func WithFeeSchedules(s FeeScheduleService) Option { return func(h *Handler) { h.feeSchedules = s } }

// WithLateFeeRules enables the /late-fee-rules operations.
func WithLateFeeRules(s LateFeeRuleService) Option { return func(h *Handler) { h.lateFeeRules = s } }

func init() {
	for op, perm := range map[string]string{
		"ListFeeSchedules": "fee.fee_schedules.view", "GetFeeSchedule": "fee.fee_schedules.view", "CreateFeeSchedule": "fee.fee_schedules.create",
		"UpdateFeeSchedule": "fee.fee_schedules.edit", "DeleteFeeSchedule": "fee.fee_schedules.delete",
		"ListLateFeeRules": "fee.late_fee_rules.view", "GetLateFeeRule": "fee.late_fee_rules.view", "CreateLateFeeRule": "fee.late_fee_rules.create",
		"UpdateLateFeeRule": "fee.late_fee_rules.edit", "DeleteLateFeeRule": "fee.late_fee_rules.delete",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "fee"}
	}
}

// feeFail is the error answer shared by these operations.
type feeFail gen.Problem

func (f feeFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f feeFail) VisitListFeeSchedulesResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitGetFeeScheduleResponse(w http.ResponseWriter) error    { return f.write(w) }
func (f feeFail) VisitCreateFeeScheduleResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitUpdateFeeScheduleResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitDeleteFeeScheduleResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitListLateFeeRulesResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitGetLateFeeRuleResponse(w http.ResponseWriter) error    { return f.write(w) }
func (f feeFail) VisitCreateLateFeeRuleResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitUpdateLateFeeRuleResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitDeleteLateFeeRuleResponse(w http.ResponseWriter) error { return f.write(w) }

func failFee(err error) (feeFail, bool) {
	var fe crud.FieldErrors
	var inUse resource.InUseError
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return feeFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return feeFail(validationProblem(fe)), true
	case errors.As(err, &inUse):
		return feeFail(problemBody(http.StatusConflict, "in_use", inUse.Message)), true
	}
	return feeFail{}, false
}

var missingFeeBody = feeFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required."))

func linkedFeeTypes(in []feelinks.FeeType) []gen.LinkedFeeType {
	out := make([]gen.LinkedFeeType, len(in))
	for i, f := range in {
		out[i] = gen.LinkedFeeType{Id: mustUUID(f.ID), Code: f.Code, Name: f.Name}
	}
	return out
}

func uuidList(in []openapi_types.UUID) []string {
	out := make([]string, len(in))
	for i, u := range in {
		out[i] = u.String()
	}
	return out
}

func strOf[T ~string](p *T) string {
	if p == nil {
		return ""
	}
	return string(*p)
}

func toGenFeeSchedule(s feeschedules.Schedule) gen.FeeSchedule {
	return gen.FeeSchedule{Id: mustUUID(s.ID), YearId: mustUUID(s.YearID), YearName: s.YearName, Name: s.Name, StartDate: apiDate(s.StartDate), EndDate: apiDate(s.EndDate),
		DueDate: apiDate(s.DueDate), FeeTypes: linkedFeeTypes(s.FeeTypes), Status: gen.FeeScheduleStatus(s.Status), CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
}

func feeScheduleInput(b gen.FeeScheduleInput) feeschedules.Input {
	return feeschedules.Input{YearID: b.YearId.String(), Name: b.Name, StartDate: b.StartDate.Format("2006-01-02"), EndDate: b.EndDate.Format("2006-01-02"),
		DueDate: b.DueDate.Format("2006-01-02"), FeeTypeIDs: uuidList(b.FeeTypeIds), Status: strOf(b.Status)}
}

// ListFeeSchedules implements GET /fee-schedules.
func (h *Handler) ListFeeSchedules(ctx context.Context, req gen.ListFeeSchedulesRequestObject) (gen.ListFeeSchedulesResponseObject, error) {
	if h.feeSchedules == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, feeschedules.SortKeys, feeschedules.DefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	f := feeschedules.Filter{YearID: derefString(uuidStrPtr(p.YearId)), FeeTypeID: derefString(uuidStrPtr(p.FeeTypeId)), Status: strOf(p.Status)}
	page, err := h.feeSchedules.List(ctx, q, f)
	if err != nil {
		return nil, err
	}
	out := gen.FeeSchedulePage{Items: make([]gen.FeeSchedule, len(page.Items)), Page: gen.PageInfo{Number: page.Page, Size: page.Size, Total: page.Total}}
	for i, it := range page.Items {
		out.Items[i] = toGenFeeSchedule(it)
	}
	return gen.ListFeeSchedules200JSONResponse(out), nil
}

// GetFeeSchedule implements GET /fee-schedules/{scheduleId}.
func (h *Handler) GetFeeSchedule(ctx context.Context, req gen.GetFeeScheduleRequestObject) (gen.GetFeeScheduleResponseObject, error) {
	if h.feeSchedules == nil {
		return nil, errNotConfigured
	}
	it, err := h.feeSchedules.Get(ctx, req.ScheduleId.String())
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetFeeSchedule200JSONResponse(toGenFeeSchedule(it)), nil
}

// CreateFeeSchedule implements POST /fee-schedules.
func (h *Handler) CreateFeeSchedule(ctx context.Context, req gen.CreateFeeScheduleRequestObject) (gen.CreateFeeScheduleResponseObject, error) {
	if h.feeSchedules == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	it, err := h.feeSchedules.Create(ctx, actorFrom(ctx), feeScheduleInput(*req.Body))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateFeeSchedule201JSONResponse(toGenFeeSchedule(it)), nil
}

// UpdateFeeSchedule implements PUT /fee-schedules/{scheduleId}.
func (h *Handler) UpdateFeeSchedule(ctx context.Context, req gen.UpdateFeeScheduleRequestObject) (gen.UpdateFeeScheduleResponseObject, error) {
	if h.feeSchedules == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	it, err := h.feeSchedules.Update(ctx, actorFrom(ctx), req.ScheduleId.String(), feeScheduleInput(*req.Body))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.UpdateFeeSchedule200JSONResponse(toGenFeeSchedule(it)), nil
}

// DeleteFeeSchedule implements DELETE /fee-schedules/{scheduleId}.
func (h *Handler) DeleteFeeSchedule(ctx context.Context, req gen.DeleteFeeScheduleRequestObject) (gen.DeleteFeeScheduleResponseObject, error) {
	if h.feeSchedules == nil {
		return nil, errNotConfigured
	}
	err := h.feeSchedules.Delete(ctx, actorFrom(ctx), req.ScheduleId.String())
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.DeleteFeeSchedule204Response{}, nil
}

func toGenLateFeeRule(r latefeerules.Rule) gen.LateFeeRule {
	return gen.LateFeeRule{Id: mustUUID(r.ID), Code: r.Code, DaysAfterDue: r.DaysAfterDue, ValueType: gen.LateFeeRuleValueType(r.ValueType), Value: r.Value, MaxCap: r.MaxCap,
		Currency: r.Currency, Description: r.Description, FeeTypes: linkedFeeTypes(r.FeeTypes), Status: gen.LateFeeRuleStatus(r.Status), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func lateFeeRuleInput(b gen.LateFeeRuleInput) latefeerules.Input {
	return latefeerules.Input{Code: b.Code, DaysAfterDue: b.DaysAfterDue, ValueType: string(b.ValueType), Value: b.Value, MaxCap: b.MaxCap, Description: b.Description,
		FeeTypeIDs: uuidList(b.FeeTypeIds), Status: strOf(b.Status)}
}

// ListLateFeeRules implements GET /late-fee-rules.
func (h *Handler) ListLateFeeRules(ctx context.Context, req gen.ListLateFeeRulesRequestObject) (gen.ListLateFeeRulesResponseObject, error) {
	if h.lateFeeRules == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, latefeerules.SortKeys, latefeerules.DefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	f := latefeerules.Filter{ValueType: strOf(p.ValueType), FeeTypeID: derefString(uuidStrPtr(p.FeeTypeId)), Status: strOf(p.Status)}
	page, err := h.lateFeeRules.List(ctx, q, f)
	if err != nil {
		return nil, err
	}
	out := gen.LateFeeRulePage{Items: make([]gen.LateFeeRule, len(page.Items)), Page: gen.PageInfo{Number: page.Page, Size: page.Size, Total: page.Total}}
	for i, it := range page.Items {
		out.Items[i] = toGenLateFeeRule(it)
	}
	return gen.ListLateFeeRules200JSONResponse(out), nil
}

// GetLateFeeRule implements GET /late-fee-rules/{ruleId}.
func (h *Handler) GetLateFeeRule(ctx context.Context, req gen.GetLateFeeRuleRequestObject) (gen.GetLateFeeRuleResponseObject, error) {
	if h.lateFeeRules == nil {
		return nil, errNotConfigured
	}
	it, err := h.lateFeeRules.Get(ctx, req.RuleId.String())
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetLateFeeRule200JSONResponse(toGenLateFeeRule(it)), nil
}

// CreateLateFeeRule implements POST /late-fee-rules.
func (h *Handler) CreateLateFeeRule(ctx context.Context, req gen.CreateLateFeeRuleRequestObject) (gen.CreateLateFeeRuleResponseObject, error) {
	if h.lateFeeRules == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	it, err := h.lateFeeRules.Create(ctx, actorFrom(ctx), lateFeeRuleInput(*req.Body))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateLateFeeRule201JSONResponse(toGenLateFeeRule(it)), nil
}

// UpdateLateFeeRule implements PUT /late-fee-rules/{ruleId}.
func (h *Handler) UpdateLateFeeRule(ctx context.Context, req gen.UpdateLateFeeRuleRequestObject) (gen.UpdateLateFeeRuleResponseObject, error) {
	if h.lateFeeRules == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	it, err := h.lateFeeRules.Update(ctx, actorFrom(ctx), req.RuleId.String(), lateFeeRuleInput(*req.Body))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.UpdateLateFeeRule200JSONResponse(toGenLateFeeRule(it)), nil
}

// DeleteLateFeeRule implements DELETE /late-fee-rules/{ruleId}.
func (h *Handler) DeleteLateFeeRule(ctx context.Context, req gen.DeleteLateFeeRuleRequestObject) (gen.DeleteLateFeeRuleResponseObject, error) {
	if h.lateFeeRules == nil {
		return nil, errNotConfigured
	}
	err := h.lateFeeRules.Delete(ctx, actorFrom(ctx), req.RuleId.String())
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.DeleteLateFeeRule204Response{}, nil
}
