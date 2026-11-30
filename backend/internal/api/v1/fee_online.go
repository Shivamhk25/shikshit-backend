package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feedeclarations"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feegateway"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/regpayments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// Registration payments (FEE-02), payment declarations (FEE-06) and online gateway payments (FEE-04): written by hand.
// The /me/... operations are for any signed-in account and only ever reach that account's own children.

// RegistrationPaymentService is what the registration payment operations need (regpayments.Service satisfies it).
type RegistrationPaymentService interface {
	List(ctx context.Context, q crud.ListQuery, f regpayments.Filter) (regpayments.Page, error)
	Get(ctx context.Context, id string) (regpayments.Payment, error)
	Post(ctx context.Context, a audit.Actor, key string, in regpayments.Input) (regpayments.Payment, bool, error)
	Cancel(ctx context.Context, a audit.Actor, id, reason string) (regpayments.Payment, error)
}

// DeclarationService is what the declaration operations need (feedeclarations.Service satisfies it).
type DeclarationService interface {
	MyDues(ctx context.Context, userID, studentID string) ([]feedeclarations.DueSchedule, error)
	Declare(ctx context.Context, a audit.Actor, userID string, in feedeclarations.Input) (feedeclarations.Declaration, error)
	Mine(ctx context.Context, userID string) ([]feedeclarations.Declaration, error)
	List(ctx context.Context, q crud.ListQuery, f feedeclarations.Filter) (crud.Page[feedeclarations.Declaration], error)
	Get(ctx context.Context, id string) (feedeclarations.Declaration, error)
	Accept(ctx context.Context, a audit.Actor, id string) (feedeclarations.Declaration, error)
	Reject(ctx context.Context, a audit.Actor, id, reason string) (feedeclarations.Declaration, error)
}

// GatewayService is what the online payment operations need (feegateway.Service satisfies it).
type GatewayService interface {
	Start(ctx context.Context, a audit.Actor, userID, key string, in feegateway.Input) (feegateway.Payment, bool, error)
	Mine(ctx context.Context, userID string) ([]feegateway.Payment, error)
	List(ctx context.Context, q crud.ListQuery, f feegateway.Filter) (crud.Page[feegateway.Payment], error)
	Get(ctx context.Context, idOrRef string) (feegateway.Payment, error)
	Check(ctx context.Context, a audit.Actor, id string) (feegateway.Payment, error)
	SandboxSettle(ctx context.Context, a audit.Actor, id, status string) (feegateway.Payment, error)
}

// WithRegistrationPayments enables the /registration-payments operations.
func WithRegistrationPayments(s RegistrationPaymentService) Option {
	return func(h *Handler) { h.regPayments = s }
}

// WithDeclarations enables the payment declaration operations.
func WithDeclarations(s DeclarationService) Option {
	return func(h *Handler) { h.declarations = s }
}

// WithGateway enables the online payment operations.
func WithGateway(s GatewayService) Option {
	return func(h *Handler) { h.gateway = s }
}

func init() {
	for op, perm := range map[string]string{
		"ListRegistrationPayments": "fee.registration_payments.view", "GetRegistrationPayment": "fee.registration_payments.view",
		"PostRegistrationPayment": "fee.registration_payments.create", "CancelRegistrationPayment": "fee.registration_payments.edit",
		"ListPaymentDeclarations": "fee.payment_declarations.view", "GetPaymentDeclaration": "fee.payment_declarations.view",
		"AcceptPaymentDeclaration": "fee.payment_declarations.edit", "RejectPaymentDeclaration": "fee.payment_declarations.edit",
		"ListGatewayPayments": "fee.payment_gateway_status.view", "GetGatewayPayment": "fee.payment_gateway_status.view",
		"CheckGatewayPayment": "fee.payment_gateway_status.edit", "SettleSandboxPayment": "fee.payment_gateway_status.edit",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "fee"}
	}
}

func (f feeFail) VisitListRegistrationPaymentsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f feeFail) VisitGetRegistrationPaymentResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitPostRegistrationPaymentResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitCancelRegistrationPaymentResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f feeFail) VisitListMyFeeDuesResponse(w http.ResponseWriter) error           { return f.write(w) }
func (f feeFail) VisitListMyFeeDeclarationsResponse(w http.ResponseWriter) error   { return f.write(w) }
func (f feeFail) VisitDeclareFeePaymentResponse(w http.ResponseWriter) error       { return f.write(w) }
func (f feeFail) VisitListPaymentDeclarationsResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitGetPaymentDeclarationResponse(w http.ResponseWriter) error   { return f.write(w) }
func (f feeFail) VisitAcceptPaymentDeclarationResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f feeFail) VisitRejectPaymentDeclarationResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f feeFail) VisitListMyFeePaymentsResponse(w http.ResponseWriter) error    { return f.write(w) }
func (f feeFail) VisitStartFeePaymentResponse(w http.ResponseWriter) error      { return f.write(w) }
func (f feeFail) VisitListGatewayPaymentsResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitGetGatewayPaymentResponse(w http.ResponseWriter) error    { return f.write(w) }
func (f feeFail) VisitCheckGatewayPaymentResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitSettleSandboxPaymentResponse(w http.ResponseWriter) error { return f.write(w) }

func failOnline(err error) (feeFail, bool) {
	switch {
	case errors.Is(err, regpayments.ErrKeyReused), errors.Is(err, feegateway.ErrKeyReused):
		return feeFail(problemBody(http.StatusConflict, "idempotency_key_reused", "This Idempotency-Key was already used for a different payment.")), true
	case errors.Is(err, feegateway.ErrNotSandbox):
		return feeFail(problemBody(http.StatusConflict, "not_sandbox", "Only sandbox payments can be settled by hand.")), true
	}
	if f, ok := failCollection(err); ok {
		return f, true
	}
	return failFee(err)
}

// signedIn returns the caller's user id for the /me operations.
func signedIn(ctx context.Context) (string, bool) {
	p, ok := PrincipalFrom(ctx)
	return p.UserID, ok && p.UserID != ""
}

var unauthenticatedFee = feeFail(problemBody(http.StatusUnauthorized, "unauthenticated", "Sign in again."))

// ---- FEE-02

func toGenRegistrationPayment(p regpayments.Payment) gen.RegistrationPayment {
	return gen.RegistrationPayment{Id: mustUUID(p.ID), Number: p.Number, RegistrationId: mustUUID(p.RegistrationID), ApplicationNumber: p.ApplicationNumber,
		ApplicantName: p.ApplicantName, ClassName: p.ClassName, YearName: p.YearName, Amount: p.Amount, Currency: "INR", Method: gen.RegistrationPaymentMethod(p.Method),
		PaidOn: apiDate(p.PaidOn), Reference: p.Reference, Note: p.Note, CollectedBy: p.CollectedBy, Status: gen.RegistrationPaymentStatus(p.Status),
		CancelledAt: p.CancelledAt, CancelReason: p.CancelReason, CreatedAt: p.CreatedAt}
}

// ListRegistrationPayments implements GET /registration-payments.
func (h *Handler) ListRegistrationPayments(ctx context.Context, req gen.ListRegistrationPaymentsRequestObject) (gen.ListRegistrationPaymentsResponseObject, error) {
	if h.regPayments == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, regpayments.SortKeys, regpayments.DefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	page, err := h.regPayments.List(ctx, q, regpayments.Filter{RegistrationID: derefString(uuidStrPtr(p.RegistrationId)), YearID: derefString(uuidStrPtr(p.YearId)),
		Method: strOf(p.Method), Status: strOf(p.Status), From: dateParam(p.From), To: dateParam(p.To)})
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.RegistrationPaymentPage{Items: make([]gen.RegistrationPayment, len(page.Items)), Page: gen.PageInfo{Number: page.Page.Page, Size: page.Size, Total: page.Total},
		TotalAmount: page.TotalAmount, Currency: "INR"}
	for i, it := range page.Items {
		out.Items[i] = toGenRegistrationPayment(it)
	}
	return gen.ListRegistrationPayments200JSONResponse(out), nil
}

// GetRegistrationPayment implements GET /registration-payments/{paymentId}.
func (h *Handler) GetRegistrationPayment(ctx context.Context, req gen.GetRegistrationPaymentRequestObject) (gen.GetRegistrationPaymentResponseObject, error) {
	if h.regPayments == nil {
		return nil, errNotConfigured
	}
	p, err := h.regPayments.Get(ctx, req.PaymentId.String())
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetRegistrationPayment200JSONResponse(toGenRegistrationPayment(p)), nil
}

// PostRegistrationPayment implements POST /registration-payments.
func (h *Handler) PostRegistrationPayment(ctx context.Context, req gen.PostRegistrationPaymentRequestObject) (gen.PostRegistrationPaymentResponseObject, error) {
	if h.regPayments == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	b := req.Body
	p, replayed, err := h.regPayments.Post(ctx, actorFrom(ctx), string(req.Params.IdempotencyKey), regpayments.Input{RegistrationID: b.RegistrationId.String(),
		Method: string(b.Method), Amount: b.Amount, PaidOn: dateParam(b.PaidOn), Reference: b.Reference, Note: b.Note})
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if replayed {
		return gen.PostRegistrationPayment200JSONResponse(toGenRegistrationPayment(p)), nil
	}
	return gen.PostRegistrationPayment201JSONResponse(toGenRegistrationPayment(p)), nil
}

// CancelRegistrationPayment implements POST /registration-payments/{paymentId}/cancel.
func (h *Handler) CancelRegistrationPayment(ctx context.Context, req gen.CancelRegistrationPaymentRequestObject) (gen.CancelRegistrationPaymentResponseObject, error) {
	if h.regPayments == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	p, err := h.regPayments.Cancel(ctx, actorFrom(ctx), req.PaymentId.String(), req.Body.Reason)
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CancelRegistrationPayment200JSONResponse(toGenRegistrationPayment(p)), nil
}

// ---- FEE-06

func toGenDeclaration(x feedeclarations.Declaration) gen.FeeDeclaration {
	return gen.FeeDeclaration{Id: mustUUID(x.ID), AckNo: x.AckNo, StudentId: mustUUID(x.StudentID), StudentName: x.StudentName, RegistrationCode: x.RegistrationCode,
		ScheduleId: mustUUID(x.ScheduleID), ScheduleName: x.ScheduleName, Amount: x.Amount, Currency: "INR", PaidOn: apiDate(x.PaidOn),
		Method: gen.FeeDeclarationMethod(x.Method), Reference: x.Reference, Note: x.Note, Status: gen.FeeDeclarationStatus(x.Status), DeclaredBy: x.DeclaredBy,
		SentBy: x.SentBy, Proposed: enumPtr[gen.FeeDeclarationProposed](x.Proposed), ProposedReason: x.ProposedReason, DecidedBy: x.DecidedBy, DecidedAt: x.DecidedAt, DecisionNote: x.DecisionNote, ReceiptId: uuidPtr(x.ReceiptID), ReceiptNumber: x.ReceiptNumber, CreatedAt: x.CreatedAt}
}

// ListMyFeeDues implements GET /me/fee-dues.
func (h *Handler) ListMyFeeDues(ctx context.Context, req gen.ListMyFeeDuesRequestObject) (gen.ListMyFeeDuesResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return unauthenticatedFee, nil
	}
	list, err := h.declarations.MyDues(ctx, uid, req.Params.StudentId.String())
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.MyFeeDues{Currency: "INR", Items: make([]gen.MyFeeDue, len(list))}
	for i, d := range list {
		out.Items[i] = gen.MyFeeDue{ScheduleId: mustUUID(d.ScheduleID), ScheduleName: d.ScheduleName, DueDate: apiDate(d.DueDate), YearName: d.YearName, TotalDue: d.TotalDue}
	}
	return gen.ListMyFeeDues200JSONResponse(out), nil
}

// ListMyFeeDeclarations implements GET /me/fee-declarations.
func (h *Handler) ListMyFeeDeclarations(ctx context.Context, _ gen.ListMyFeeDeclarationsRequestObject) (gen.ListMyFeeDeclarationsResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return unauthenticatedFee, nil
	}
	list, err := h.declarations.Mine(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := gen.FeeDeclarationList{Items: make([]gen.FeeDeclaration, len(list))}
	for i, x := range list {
		out.Items[i] = toGenDeclaration(x)
	}
	return gen.ListMyFeeDeclarations200JSONResponse(out), nil
}

// DeclareFeePayment implements POST /me/fee-declarations.
func (h *Handler) DeclareFeePayment(ctx context.Context, req gen.DeclareFeePaymentRequestObject) (gen.DeclareFeePaymentResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return unauthenticatedFee, nil
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	b := req.Body
	x, err := h.declarations.Declare(ctx, actorFrom(ctx), uid, feedeclarations.Input{StudentID: b.StudentId.String(), ScheduleID: b.ScheduleId.String(), Amount: b.Amount,
		PaidOn: b.PaidOn.Format("2006-01-02"), Method: string(b.Method), Reference: b.Reference, Note: b.Note})
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.DeclareFeePayment201JSONResponse(toGenDeclaration(x)), nil
}

// ListPaymentDeclarations implements GET /payment-declarations.
func (h *Handler) ListPaymentDeclarations(ctx context.Context, req gen.ListPaymentDeclarationsRequestObject) (gen.ListPaymentDeclarationsResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, feedeclarations.SortKeys, feedeclarations.DefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	page, err := h.declarations.List(ctx, q, feedeclarations.Filter{Status: strOf(p.Status), StudentID: derefString(uuidStrPtr(p.StudentId)), ScheduleID: derefString(uuidStrPtr(p.ScheduleId))})
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeeDeclarationPage{Items: make([]gen.FeeDeclaration, len(page.Items)), Page: gen.PageInfo{Number: page.Page, Size: page.Size, Total: page.Total}}
	for i, x := range page.Items {
		out.Items[i] = toGenDeclaration(x)
	}
	return gen.ListPaymentDeclarations200JSONResponse(out), nil
}

// GetPaymentDeclaration implements GET /payment-declarations/{declarationId}.
func (h *Handler) GetPaymentDeclaration(ctx context.Context, req gen.GetPaymentDeclarationRequestObject) (gen.GetPaymentDeclarationResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	x, err := h.declarations.Get(ctx, req.DeclarationId.String())
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetPaymentDeclaration200JSONResponse(toGenDeclaration(x)), nil
}

// AcceptPaymentDeclaration implements POST /payment-declarations/{declarationId}/accept.
func (h *Handler) AcceptPaymentDeclaration(ctx context.Context, req gen.AcceptPaymentDeclarationRequestObject) (gen.AcceptPaymentDeclarationResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	x, err := h.declarations.Accept(ctx, actorFrom(ctx), req.DeclarationId.String())
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.AcceptPaymentDeclaration200JSONResponse(toGenDeclaration(x)), nil
}

// RejectPaymentDeclaration implements POST /payment-declarations/{declarationId}/reject.
func (h *Handler) RejectPaymentDeclaration(ctx context.Context, req gen.RejectPaymentDeclarationRequestObject) (gen.RejectPaymentDeclarationResponseObject, error) {
	if h.declarations == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	x, err := h.declarations.Reject(ctx, actorFrom(ctx), req.DeclarationId.String(), req.Body.Reason)
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.RejectPaymentDeclaration200JSONResponse(toGenDeclaration(x)), nil
}

// ---- FEE-04

func toGenGatewayPayment(p feegateway.Payment) gen.GatewayPayment {
	return gen.GatewayPayment{Id: mustUUID(p.ID), Ref: p.Ref, Provider: p.Provider, StudentId: mustUUID(p.StudentID), StudentName: p.StudentName, RegistrationCode: p.RegistrationCode,
		ScheduleId: mustUUID(p.ScheduleID), ScheduleName: p.ScheduleName, Amount: p.Amount, Currency: "INR", Status: gen.GatewayPaymentStatus(p.Status),
		CheckoutUrl: p.CheckoutURL, FailureReason: p.FailureReason, ReviewNote: p.ReviewNote, PaidAt: p.PaidAt, CheckedAt: p.CheckedAt,
		ReceiptId: uuidPtr(p.ReceiptID), ReceiptNumber: p.ReceiptNumber, InitiatedBy: p.InitiatedBy, CreatedAt: p.CreatedAt}
}

// ListMyFeePayments implements GET /me/fee-payments.
func (h *Handler) ListMyFeePayments(ctx context.Context, _ gen.ListMyFeePaymentsRequestObject) (gen.ListMyFeePaymentsResponseObject, error) {
	if h.gateway == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return unauthenticatedFee, nil
	}
	list, err := h.gateway.Mine(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := gen.GatewayPaymentList{Items: make([]gen.GatewayPayment, len(list))}
	for i, p := range list {
		out.Items[i] = toGenGatewayPayment(p)
	}
	return gen.ListMyFeePayments200JSONResponse(out), nil
}

// StartFeePayment implements POST /me/fee-payments.
func (h *Handler) StartFeePayment(ctx context.Context, req gen.StartFeePaymentRequestObject) (gen.StartFeePaymentResponseObject, error) {
	if h.gateway == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	if !ok {
		return unauthenticatedFee, nil
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	b := req.Body
	p, replayed, err := h.gateway.Start(ctx, actorFrom(ctx), uid, string(req.Params.IdempotencyKey), feegateway.Input{StudentID: b.StudentId.String(), ScheduleID: b.ScheduleId.String(), Amount: b.Amount})
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if replayed {
		return gen.StartFeePayment200JSONResponse(toGenGatewayPayment(p)), nil
	}
	return gen.StartFeePayment201JSONResponse(toGenGatewayPayment(p)), nil
}

// ListGatewayPayments implements GET /payment-gateway-status.
func (h *Handler) ListGatewayPayments(ctx context.Context, req gen.ListGatewayPaymentsRequestObject) (gen.ListGatewayPaymentsResponseObject, error) {
	if h.gateway == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, feegateway.SortKeys, feegateway.DefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	page, err := h.gateway.List(ctx, q, feegateway.Filter{Status: strOf(p.Status), NeedsReview: p.NeedsReview != nil && *p.NeedsReview})
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.GatewayPaymentPage{Items: make([]gen.GatewayPayment, len(page.Items)), Page: gen.PageInfo{Number: page.Page, Size: page.Size, Total: page.Total}}
	for i, it := range page.Items {
		out.Items[i] = toGenGatewayPayment(it)
	}
	return gen.ListGatewayPayments200JSONResponse(out), nil
}

// GetGatewayPayment implements GET /payment-gateway-status/{paymentRef}.
func (h *Handler) GetGatewayPayment(ctx context.Context, req gen.GetGatewayPaymentRequestObject) (gen.GetGatewayPaymentResponseObject, error) {
	if h.gateway == nil {
		return nil, errNotConfigured
	}
	p, err := h.gateway.Get(ctx, req.PaymentRef)
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetGatewayPayment200JSONResponse(toGenGatewayPayment(p)), nil
}

// CheckGatewayPayment implements POST /payment-gateway-status/{paymentRef}/check.
func (h *Handler) CheckGatewayPayment(ctx context.Context, req gen.CheckGatewayPaymentRequestObject) (gen.CheckGatewayPaymentResponseObject, error) {
	if h.gateway == nil {
		return nil, errNotConfigured
	}
	p, err := h.gateway.Check(ctx, actorFrom(ctx), req.PaymentRef)
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CheckGatewayPayment200JSONResponse(toGenGatewayPayment(p)), nil
}

// SettleSandboxPayment implements POST /payment-gateway-status/{paymentRef}/sandbox-settle.
func (h *Handler) SettleSandboxPayment(ctx context.Context, req gen.SettleSandboxPaymentRequestObject) (gen.SettleSandboxPaymentResponseObject, error) {
	if h.gateway == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	p, err := h.gateway.SandboxSettle(ctx, actorFrom(ctx), req.PaymentRef, string(req.Body.Status))
	if f, ok := failOnline(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.SettleSandboxPayment200JSONResponse(toGenGatewayPayment(p)), nil
}
