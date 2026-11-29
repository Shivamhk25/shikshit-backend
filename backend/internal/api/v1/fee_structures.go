package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feestructures"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// FeeStructureService is what the fee structure operations need (feestructures.Service satisfies it).
type FeeStructureService interface {
	Get(ctx context.Context, yearID, classID string) (feestructures.Matrix, error)
	Save(ctx context.Context, a audit.Actor, yearID, classID string, items []feestructures.Item) (feestructures.Result, error)
}

// WithFeeStructures enables the /fee-structures operations.
func WithFeeStructures(s FeeStructureService) Option { return func(h *Handler) { h.feeStructures = s } }

func init() {
	operationAccess["GetFeeStructure"] = struct{ Permission, Module string }{"fee.fee_structures.view", "fee"}
	operationAccess["SaveFeeStructure"] = struct{ Permission, Module string }{"fee.fee_structures.edit", "fee"}
}

type structureFail gen.Problem

func (f structureFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f structureFail) VisitGetFeeStructureResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f structureFail) VisitSaveFeeStructureResponse(w http.ResponseWriter) error { return f.write(w) }

func failStructure(err error) (structureFail, bool) {
	var fe crud.FieldErrors
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return structureFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return structureFail(validationProblem(fe)), true
	}
	return structureFail{}, false
}

// GetFeeStructure implements GET /fee-structures.
func (h *Handler) GetFeeStructure(ctx context.Context, req gen.GetFeeStructureRequestObject) (gen.GetFeeStructureResponseObject, error) {
	if h.feeStructures == nil {
		return nil, errNotConfigured
	}
	m, err := h.feeStructures.Get(ctx, req.Params.YearId.String(), req.Params.ClassId.String())
	if f, ok := failStructure(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeeStructure{YearId: mustUUID(m.YearID), YearName: m.YearName, ClassId: mustUUID(m.ClassID), ClassName: m.ClassName, Currency: "INR", Total: m.Total,
		Rows: make([]gen.FeeStructureRow, len(m.Rows))}
	for i, r := range m.Rows {
		out.Rows[i] = gen.FeeStructureRow{FeeTypeId: mustUUID(r.FeeTypeID), FeeTypeCode: r.FeeTypeCode, FeeTypeName: r.FeeTypeName, CategoryName: r.CategoryName,
			Frequency: gen.FeeStructureRowFrequency(r.Frequency), Status: gen.FeeStructureRowStatus(r.Status), Amount: r.Amount}
	}
	return gen.GetFeeStructure200JSONResponse(out), nil
}

// SaveFeeStructure implements PUT /fee-structures.
func (h *Handler) SaveFeeStructure(ctx context.Context, req gen.SaveFeeStructureRequestObject) (gen.SaveFeeStructureResponseObject, error) {
	if h.feeStructures == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return structureFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	items := make([]feestructures.Item, len(req.Body.Items))
	for i, it := range req.Body.Items {
		items[i] = feestructures.Item{FeeTypeID: it.FeeTypeId.String(), Amount: it.Amount}
	}
	res, err := h.feeStructures.Save(ctx, actorFrom(ctx), req.Body.YearId.String(), req.Body.ClassId.String(), items)
	if f, ok := failStructure(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SaveFeeStructure200JSONResponse(gen.FeeStructureResult{Created: res.Created, Updated: res.Updated, Removed: res.Removed, Unchanged: res.Unchanged}), nil
}
