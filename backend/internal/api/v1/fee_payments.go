package apiv1

import (
	"context"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// Payments (FEE-15): written by hand, a read-only list over the counter's receipts.

// PaymentService is what the payments operations need (feecollection.Service satisfies it).
type PaymentService interface {
	Payments(ctx context.Context, q crud.ListQuery, f feecollection.PaymentFilter) (feecollection.PaymentPage, error)
	Receipt(ctx context.Context, id string) (feecollection.Receipt, error)
}

// WithPayments enables the /payments operations.
func WithPayments(s PaymentService) Option {
	return func(h *Handler) { h.payments = s }
}

func (f feeFail) VisitListPaymentsResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitGetPaymentResponse(w http.ResponseWriter) error   { return f.write(w) }

// ListPayments implements GET /payments.
func (h *Handler) ListPayments(ctx context.Context, req gen.ListPaymentsRequestObject) (gen.ListPaymentsResponseObject, error) {
	if h.payments == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, feecollection.PaymentSortKeys, feecollection.PaymentDefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	f := feecollection.PaymentFilter{StudentID: derefString(uuidStrPtr(p.StudentId)), ScheduleID: derefString(uuidStrPtr(p.ScheduleId)),
		YearID: derefString(uuidStrPtr(p.YearId)), Method: strOf(p.Method), From: dateParam(p.From), To: dateParam(p.To)}
	page, err := h.payments.Payments(ctx, q, f)
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeePaymentPage{Items: make([]gen.FeePayment, len(page.Items)), Page: gen.PageInfo{Number: page.Page.Page, Size: page.Size, Total: page.Total},
		TotalAmount: page.TotalAmount, Currency: "INR"}
	for i, it := range page.Items {
		out.Items[i] = gen.FeePayment{Id: mustUUID(it.ID), Number: it.Number, StudentId: mustUUID(it.StudentID), StudentName: it.StudentName,
			RegistrationCode: it.RegistrationCode, ScheduleId: mustUUID(it.ScheduleID), ScheduleName: it.ScheduleName, YearId: mustUUID(it.YearID),
			YearName: it.YearName, Method: gen.FeePaymentMethod(it.Method), PaidOn: apiDate(it.PaidOn), Reference: it.Reference,
			CollectedBy: it.CollectedBy, Amount: it.Amount, Currency: "INR", CreatedAt: it.CreatedAt}
	}
	return gen.ListPayments200JSONResponse(out), nil
}

// GetPayment implements GET /payments/{paymentId}.
func (h *Handler) GetPayment(ctx context.Context, req gen.GetPaymentRequestObject) (gen.GetPaymentResponseObject, error) {
	if h.payments == nil {
		return nil, errNotConfigured
	}
	r, err := h.payments.Receipt(ctx, req.PaymentId.String())
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetPayment200JSONResponse(toGenFeeReceipt(r)), nil
}
