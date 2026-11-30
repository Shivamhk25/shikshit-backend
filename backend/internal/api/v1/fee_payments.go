package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// Payments (FEE-15) and payment refunds (FEE-16): written by hand, over the counter's receipts.

// PaymentService is what the payments operations need (feecollection.Service satisfies it).
type PaymentService interface {
	Payments(ctx context.Context, q crud.ListQuery, f feecollection.PaymentFilter) (feecollection.PaymentPage, error)
	Receipt(ctx context.Context, id string) (feecollection.Receipt, error)
	RefundOptions(ctx context.Context, receiptID string) (feecollection.RefundOptions, error)
	Refunds(ctx context.Context, q crud.ListQuery, f feecollection.RefundFilter) (feecollection.RefundPage, error)
	Refund(ctx context.Context, id string) (feecollection.Refund, error)
	PostRefund(ctx context.Context, a audit.Actor, key string, in feecollection.RefundInput) (feecollection.Refund, bool, error)
}

// WithPayments enables the /payments operations.
func WithPayments(s PaymentService) Option {
	return func(h *Handler) { h.payments = s }
}

func (f feeFail) VisitListPaymentsResponse(w http.ResponseWriter) error            { return f.write(w) }
func (f feeFail) VisitGetPaymentResponse(w http.ResponseWriter) error              { return f.write(w) }
func (f feeFail) VisitGetPaymentRefundOptionsResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitListPaymentRefundsResponse(w http.ResponseWriter) error      { return f.write(w) }
func (f feeFail) VisitGetPaymentRefundResponse(w http.ResponseWriter) error        { return f.write(w) }
func (f feeFail) VisitPostPaymentRefundResponse(w http.ResponseWriter) error       { return f.write(w) }

func init() {
	for op, perm := range map[string]string{
		"GetPaymentRefundOptions": "fee.payment_refunds.view", "ListPaymentRefunds": "fee.payment_refunds.view",
		"GetPaymentRefund": "fee.payment_refunds.view", "PostPaymentRefund": "fee.payment_refunds.create",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "fee"}
	}
}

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
			CollectedBy: it.CollectedBy, Amount: it.Amount, Status: gen.FeePaymentStatus(it.Status), Refunded: it.Refunded, Currency: "INR", CreatedAt: it.CreatedAt}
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

func failRefund(err error) (feeFail, bool) {
	if errors.Is(err, feecollection.ErrRefundKeyReused) {
		return feeFail(problemBody(http.StatusConflict, "idempotency_key_reused", "This Idempotency-Key was already used for a different refund.")), true
	}
	return failFee(err)
}

func toGenFeeRefund(f feecollection.Refund) gen.FeeRefund {
	out := gen.FeeRefund{Id: mustUUID(f.ID), Number: f.Number, ReceiptId: mustUUID(f.ReceiptID), ReceiptNumber: f.ReceiptNumber, StudentId: mustUUID(f.StudentID),
		StudentName: f.StudentName, RegistrationCode: f.RegistrationCode, YearName: f.YearName, Kind: gen.FeeRefundKind(f.Kind), Status: gen.FeeRefundStatus(f.Status), DecidedBy: f.DecidedBy, Amount: f.Amount, Currency: "INR",
		RefundedOn: apiDate(f.RefundedOn), Method: gen.FeeRefundMethod(f.Method), Reference: f.Reference, Reason: f.Reason, RefundedBy: f.RefundedBy,
		Lines: make([]gen.FeeRefundLine, len(f.Lines)), CreatedAt: f.CreatedAt}
	for i, l := range f.Lines {
		out.Lines[i] = gen.FeeRefundLine{FeeTypeId: mustUUID(l.FeeTypeID), Name: l.Name, Amount: l.Amount}
	}
	return out
}

// GetPaymentRefundOptions implements GET /payments/{paymentId}/refund-options.
func (h *Handler) GetPaymentRefundOptions(ctx context.Context, req gen.GetPaymentRefundOptionsRequestObject) (gen.GetPaymentRefundOptionsResponseObject, error) {
	if h.payments == nil {
		return nil, errNotConfigured
	}
	o, err := h.payments.RefundOptions(ctx, req.PaymentId.String())
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeeRefundOptions{ReceiptId: mustUUID(o.ReceiptID), Number: o.Number, Amount: o.Amount, Refunded: o.Refunded, Cancelled: o.Cancelled,
		Cancellable: o.Cancellable, Lines: make([]gen.FeeRefundOptionLine, len(o.Lines))}
	for i, l := range o.Lines {
		out.Lines[i] = gen.FeeRefundOptionLine{FeeTypeId: mustUUID(l.FeeTypeID), Name: l.Name, IsRefundable: l.IsRefundable, Paid: l.Paid, Refunded: l.Refunded, Refundable: l.Refundable}
	}
	return gen.GetPaymentRefundOptions200JSONResponse(out), nil
}

// ListPaymentRefunds implements GET /payment-refunds.
func (h *Handler) ListPaymentRefunds(ctx context.Context, req gen.ListPaymentRefundsRequestObject) (gen.ListPaymentRefundsResponseObject, error) {
	if h.payments == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, feecollection.RefundSortKeys, feecollection.RefundDefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	f := feecollection.RefundFilter{StudentID: derefString(uuidStrPtr(p.StudentId)), ReceiptID: derefString(uuidStrPtr(p.ReceiptId)), Kind: strOf(p.Kind), From: dateParam(p.From), To: dateParam(p.To), Status: strOf(p.Status)}
	page, err := h.payments.Refunds(ctx, q, f)
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeeRefundPage{Items: make([]gen.FeeRefund, len(page.Items)), Page: gen.PageInfo{Number: page.Page.Page, Size: page.Size, Total: page.Total}, TotalAmount: page.TotalAmount, Currency: "INR"}
	for i, it := range page.Items {
		out.Items[i] = toGenFeeRefund(it)
	}
	return gen.ListPaymentRefunds200JSONResponse(out), nil
}

// GetPaymentRefund implements GET /payment-refunds/{refundId}.
func (h *Handler) GetPaymentRefund(ctx context.Context, req gen.GetPaymentRefundRequestObject) (gen.GetPaymentRefundResponseObject, error) {
	if h.payments == nil {
		return nil, errNotConfigured
	}
	f, err := h.payments.Refund(ctx, req.RefundId.String())
	if fail, ok := failFee(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetPaymentRefund200JSONResponse(toGenFeeRefund(f)), nil
}

// PostPaymentRefund implements POST /payment-refunds.
func (h *Handler) PostPaymentRefund(ctx context.Context, req gen.PostPaymentRefundRequestObject) (gen.PostPaymentRefundResponseObject, error) {
	if h.payments == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	b := req.Body
	in := feecollection.RefundInput{ReceiptID: b.ReceiptId.String(), Kind: string(b.Kind), RefundedOn: dateParam(b.RefundedOn), Method: string(b.Method), Reason: b.Reason, Reference: b.Reference}
	if b.Lines != nil {
		for _, l := range *b.Lines {
			in.Lines = append(in.Lines, feecollection.RefundLineInput{FeeTypeID: l.FeeTypeId.String(), Amount: l.Amount})
		}
	}
	f, replayed, err := h.payments.PostRefund(ctx, actorFrom(ctx), string(req.Params.IdempotencyKey), in)
	if fail, ok := failRefund(err); ok {
		return fail, nil
	}
	if err != nil {
		return nil, err
	}
	if replayed {
		return gen.PostPaymentRefund200JSONResponse(toGenFeeRefund(f)), nil
	}
	return gen.PostPaymentRefund201JSONResponse(toGenFeeRefund(f)), nil
}
