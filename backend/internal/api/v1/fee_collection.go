package apiv1

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/feecollection"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/fee/studentconcessions"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/pdf"
)

// Student concessions (FEE-03) and fee collection (FEE-01): written by hand.

// StudentConcessionService is what the student concession operations need (studentconcessions.Service satisfies it).
type StudentConcessionService interface {
	List(ctx context.Context, q crud.ListQuery, f studentconcessions.Filter) (crud.Page[studentconcessions.Concession], error)
	Get(ctx context.Context, id string) (studentconcessions.Concession, error)
	Create(ctx context.Context, a audit.Actor, in studentconcessions.Input) (studentconcessions.Concession, error)
	Update(ctx context.Context, a audit.Actor, id string, in studentconcessions.Input) (studentconcessions.Concession, error)
	Delete(ctx context.Context, a audit.Actor, id string) error
}

// FeeCollectionService is what the fee collection operations need (feecollection.Service satisfies it).
type FeeCollectionService interface {
	Roster(ctx context.Context, scheduleID, classID, sectionID, paidOn string) ([]feecollection.RosterStudent, error)
	Dues(ctx context.Context, scheduleID, studentID, paidOn string) (feecollection.Dues, error)
	Post(ctx context.Context, a audit.Actor, key string, in feecollection.PostInput) (feecollection.Receipt, bool, error)
	Receipt(ctx context.Context, id string) (feecollection.Receipt, error)
	// AccountReceipt is a receipt of the signed-in account's child or of the student themself, audited (SLF-07).
	AccountReceipt(ctx context.Context, a audit.Actor, userID, receiptID string) (feecollection.Receipt, error)
}

// WithStudentConcessions enables the /student-concessions operations.
func WithStudentConcessions(s StudentConcessionService) Option {
	return func(h *Handler) { h.studentConcessions = s }
}

// WithFeeCollection enables the /fee-collection operations.
func WithFeeCollection(s FeeCollectionService) Option {
	return func(h *Handler) { h.feeCollection = s }
}

func init() {
	for op, perm := range map[string]string{
		"ListStudentConcessions": "fee.student_concessions.view", "GetStudentConcession": "fee.student_concessions.view",
		"CreateStudentConcession": "fee.student_concessions.create", "UpdateStudentConcession": "fee.student_concessions.edit",
		"DeleteStudentConcession": "fee.student_concessions.delete",
		"GetFeeCollectionRoster":  "fee.fee_collection.view", "GetFeeDues": "fee.fee_collection.view", "PostFeePayment": "fee.fee_collection.create",
		"GetFeeReceipt": "fee.fee_collection.view", "GetFeeReceiptPdf": "fee.fee_collection.view", "GetPaymentReceiptPdf": "fee.payments.view",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "fee"}
	}
}

func (f feeFail) VisitListStudentConcessionsResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitGetStudentConcessionResponse(w http.ResponseWriter) error    { return f.write(w) }
func (f feeFail) VisitCreateStudentConcessionResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitUpdateStudentConcessionResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitDeleteStudentConcessionResponse(w http.ResponseWriter) error { return f.write(w) }
func (f feeFail) VisitGetFeeCollectionRosterResponse(w http.ResponseWriter) error  { return f.write(w) }
func (f feeFail) VisitGetFeeDuesResponse(w http.ResponseWriter) error              { return f.write(w) }
func (f feeFail) VisitPostFeePaymentResponse(w http.ResponseWriter) error          { return f.write(w) }
func (f feeFail) VisitGetFeeReceiptResponse(w http.ResponseWriter) error           { return f.write(w) }
func (f feeFail) VisitGetFeeReceiptPdfResponse(w http.ResponseWriter) error        { return f.write(w) }
func (f feeFail) VisitGetPaymentReceiptPdfResponse(w http.ResponseWriter) error    { return f.write(w) }

func toGenStudentConcession(c studentconcessions.Concession) gen.StudentConcession {
	return gen.StudentConcession{Id: mustUUID(c.ID), StudentId: mustUUID(c.StudentID), StudentName: c.StudentName, RegistrationCode: c.RegistrationCode,
		ConcessionTypeId: mustUUID(c.ConcessionTypeID), ConcessionTypeCode: c.ConcessionTypeCode, ConcessionTypeName: c.ConcessionTypeName,
		ValueType: gen.StudentConcessionValueType(c.ValueType), Value: c.Value, EffectiveFrom: apiDate(c.EffectiveFrom), EffectiveUntil: apiDatePtr(c.EffectiveUntil),
		Note: c.Note, FeeTypes: linkedFeeTypes(c.FeeTypes), Status: gen.StudentConcessionStatus(c.Status), CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}

func dateStrPtr(d *openapi_types.Date) *string {
	if d == nil {
		return nil
	}
	s := d.Format("2006-01-02")
	return &s
}

func studentConcessionInput(b gen.StudentConcessionInput) studentconcessions.Input {
	return studentconcessions.Input{StudentID: b.StudentId.String(), ConcessionTypeID: b.ConcessionTypeId.String(), Value: b.Value,
		EffectiveFrom: b.EffectiveFrom.Format("2006-01-02"), EffectiveUntil: dateStrPtr(b.EffectiveUntil), Note: b.Note, FeeTypeIDs: uuidList(b.FeeTypeIds), Status: strOf(b.Status)}
}

// ListStudentConcessions implements GET /student-concessions.
func (h *Handler) ListStudentConcessions(ctx context.Context, req gen.ListStudentConcessionsRequestObject) (gen.ListStudentConcessionsResponseObject, error) {
	if h.studentConcessions == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	q, qerr := listQuery(p.Page, p.PageSize, p.Sort, p.Q, studentconcessions.SortKeys, studentconcessions.DefaultSort)
	if qerr != nil {
		return feeFail(validationProblem(qerr)), nil
	}
	f := studentconcessions.Filter{StudentID: derefString(uuidStrPtr(p.StudentId)), ConcessionTypeID: derefString(uuidStrPtr(p.ConcessionTypeId)),
		FeeTypeID: derefString(uuidStrPtr(p.FeeTypeId)), Status: strOf(p.Status)}
	page, err := h.studentConcessions.List(ctx, q, f)
	if err != nil {
		return nil, err
	}
	out := gen.StudentConcessionPage{Items: make([]gen.StudentConcession, len(page.Items)), Page: gen.PageInfo{Number: page.Page, Size: page.Size, Total: page.Total}}
	for i, it := range page.Items {
		out.Items[i] = toGenStudentConcession(it)
	}
	return gen.ListStudentConcessions200JSONResponse(out), nil
}

// GetStudentConcession implements GET /student-concessions/{concessionId}.
func (h *Handler) GetStudentConcession(ctx context.Context, req gen.GetStudentConcessionRequestObject) (gen.GetStudentConcessionResponseObject, error) {
	if h.studentConcessions == nil {
		return nil, errNotConfigured
	}
	it, err := h.studentConcessions.Get(ctx, req.ConcessionId.String())
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetStudentConcession200JSONResponse(toGenStudentConcession(it)), nil
}

// CreateStudentConcession implements POST /student-concessions.
func (h *Handler) CreateStudentConcession(ctx context.Context, req gen.CreateStudentConcessionRequestObject) (gen.CreateStudentConcessionResponseObject, error) {
	if h.studentConcessions == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	it, err := h.studentConcessions.Create(ctx, actorFrom(ctx), studentConcessionInput(*req.Body))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateStudentConcession201JSONResponse(toGenStudentConcession(it)), nil
}

// UpdateStudentConcession implements PUT /student-concessions/{concessionId}.
func (h *Handler) UpdateStudentConcession(ctx context.Context, req gen.UpdateStudentConcessionRequestObject) (gen.UpdateStudentConcessionResponseObject, error) {
	if h.studentConcessions == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	it, err := h.studentConcessions.Update(ctx, actorFrom(ctx), req.ConcessionId.String(), studentConcessionInput(*req.Body))
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.UpdateStudentConcession200JSONResponse(toGenStudentConcession(it)), nil
}

// DeleteStudentConcession implements DELETE /student-concessions/{concessionId}.
func (h *Handler) DeleteStudentConcession(ctx context.Context, req gen.DeleteStudentConcessionRequestObject) (gen.DeleteStudentConcessionResponseObject, error) {
	if h.studentConcessions == nil {
		return nil, errNotConfigured
	}
	err := h.studentConcessions.Delete(ctx, actorFrom(ctx), req.ConcessionId.String())
	if f, ok := failFee(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.DeleteStudentConcession204Response{}, nil
}

func dateParam(d *openapi_types.Date) string {
	if d == nil {
		return ""
	}
	return d.Format("2006-01-02")
}

func failCollection(err error) (feeFail, bool) {
	if errors.Is(err, feecollection.ErrKeyReused) {
		return feeFail(problemBody(http.StatusConflict, "idempotency_key_reused", "This Idempotency-Key was already used for a different payment.")), true
	}
	return failFee(err)
}

// GetFeeCollectionRoster implements GET /fee-collection/roster.
func (h *Handler) GetFeeCollectionRoster(ctx context.Context, req gen.GetFeeCollectionRosterRequestObject) (gen.GetFeeCollectionRosterResponseObject, error) {
	if h.feeCollection == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	list, err := h.feeCollection.Roster(ctx, p.ScheduleId.String(), p.ClassId.String(), p.SectionId.String(), dateParam(p.PaidOn))
	if f, ok := failCollection(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]gen.FeeRosterStudent, len(list))
	for i, s := range list {
		items[i] = gen.FeeRosterStudent{StudentId: mustUUID(s.StudentID), Name: s.Name, RegistrationCode: s.RegistrationCode, RollNumber: s.RollNumber, TotalDue: s.TotalDue, Paid: s.Paid}
	}
	return gen.GetFeeCollectionRoster200JSONResponse{Items: items}, nil
}

// GetFeeDues implements GET /fee-collection/dues.
func (h *Handler) GetFeeDues(ctx context.Context, req gen.GetFeeDuesRequestObject) (gen.GetFeeDuesResponseObject, error) {
	if h.feeCollection == nil {
		return nil, errNotConfigured
	}
	p := req.Params
	d, err := h.feeCollection.Dues(ctx, p.ScheduleId.String(), p.StudentId.String(), dateParam(p.PaidOn))
	if f, ok := failCollection(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	out := gen.FeeDues{StudentId: mustUUID(d.StudentID), StudentName: d.StudentName, RegistrationCode: d.RegistrationCode, ClassName: d.ClassName, SectionName: d.SectionName,
		ScheduleId: mustUUID(d.ScheduleID), ScheduleName: d.ScheduleName, DueDate: apiDate(d.DueDate), PaidOn: apiDate(d.PaidOn), Currency: "INR", TotalDue: d.TotalDue,
		Lines: make([]gen.FeeDueLine, len(d.Lines)), LateFees: make([]gen.FeeLateFee, len(d.LateFees))}
	for i, l := range d.Lines {
		out.Lines[i] = gen.FeeDueLine{FeeTypeId: mustUUID(l.FeeTypeID), Code: l.Code, Name: l.Name, CategoryName: l.CategoryName, Gross: l.Gross, Concession: l.Concession, Net: l.Net, Paid: l.Paid, Due: l.Due}
	}
	for i, l := range d.LateFees {
		out.LateFees[i] = gen.FeeLateFee{RuleId: mustUUID(l.RuleID), Code: l.Code, Amount: l.Amount, Paid: l.Paid, Due: l.Due}
	}
	return gen.GetFeeDues200JSONResponse(out), nil
}

func toGenFeeReceipt(r feecollection.Receipt) gen.FeeReceipt {
	out := gen.FeeReceipt{Id: mustUUID(r.ID), Number: r.Number, StudentId: mustUUID(r.StudentID), StudentName: r.StudentName, RegistrationCode: r.RegistrationCode,
		ClassName: r.ClassName, SectionName: r.SectionName, ScheduleId: mustUUID(r.ScheduleID), ScheduleName: r.ScheduleName, YearName: r.YearName,
		Method: gen.FeeReceiptMethod(r.Method), PaidOn: apiDate(r.PaidOn), Reference: r.Reference, Note: r.Note, CollectedBy: r.CollectedBy, Amount: r.Amount,
		Currency: "INR", CreatedAt: r.CreatedAt, Lines: make([]gen.FeeReceiptLine, len(r.Lines))}
	for i, l := range r.Lines {
		out.Lines[i] = gen.FeeReceiptLine{Kind: gen.FeeReceiptLineKind(l.Kind), Label: l.Label, Amount: l.Amount}
	}
	return out
}

// PostFeePayment implements POST /fee-collection/payments.
func (h *Handler) PostFeePayment(ctx context.Context, req gen.PostFeePaymentRequestObject) (gen.PostFeePaymentResponseObject, error) {
	if h.feeCollection == nil {
		return nil, errNotConfigured
	}
	if req.Body == nil {
		return missingFeeBody, nil
	}
	b := req.Body
	in := feecollection.PostInput{StudentID: b.StudentId.String(), ScheduleID: b.ScheduleId.String(), Method: string(b.Method), Amount: b.Amount,
		PaidOn: dateParam(b.PaidOn), Reference: b.Reference, Note: b.Note}
	r, replayed, err := h.feeCollection.Post(ctx, actorFrom(ctx), string(req.Params.IdempotencyKey), in)
	if f, ok := failCollection(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if replayed {
		return gen.PostFeePayment200JSONResponse(toGenFeeReceipt(r)), nil
	}
	return gen.PostFeePayment201JSONResponse(toGenFeeReceipt(r)), nil
}

// GetFeeReceipt implements GET /fee-collection/receipts/{receiptId}.
func (h *Handler) GetFeeReceipt(ctx context.Context, req gen.GetFeeReceiptRequestObject) (gen.GetFeeReceiptResponseObject, error) {
	if h.feeCollection == nil {
		return nil, errNotConfigured
	}
	r, err := h.feeCollection.Receipt(ctx, req.ReceiptId.String())
	if f, ok := failCollection(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetFeeReceipt200JSONResponse(toGenFeeReceipt(r)), nil
}

// rupeesText writes paise as Rs 1,250.50 (ASCII, so the Latin-only PDF fonts draw it).
func rupeesText(paise int) string {
	whole, frac := paise/100, paise%100
	s := fmt.Sprintf("%d", whole)
	// Indian grouping: last three digits, then pairs
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		s = strings.Join(parts, ",") + "," + tail
	}
	if frac == 0 {
		return "Rs " + s
	}
	return fmt.Sprintf("Rs %s.%02d", s, frac)
}

// GetFeeReceiptPdf implements GET /fee-collection/receipts/{receiptId}/receipt.pdf.
func (h *Handler) GetFeeReceiptPdf(ctx context.Context, req gen.GetFeeReceiptPdfRequestObject) (gen.GetFeeReceiptPdfResponseObject, error) {
	data, name, fail, err := h.receiptPDF(ctx, req.ReceiptId.String())
	if fail != nil {
		return *fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetFeeReceiptPdf200ApplicationpdfResponse{Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetFeeReceiptPdf200ResponseHeaders{ContentDisposition: `attachment; filename="` + name + `"`}}, nil
}

// GetPaymentReceiptPdf implements GET /payments/{paymentId}/receipt.pdf: the same PDF for people who see payments.
func (h *Handler) GetPaymentReceiptPdf(ctx context.Context, req gen.GetPaymentReceiptPdfRequestObject) (gen.GetPaymentReceiptPdfResponseObject, error) {
	data, name, fail, err := h.receiptPDF(ctx, req.PaymentId.String())
	if fail != nil {
		return *fail, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetPaymentReceiptPdf200ApplicationpdfResponse{Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetPaymentReceiptPdf200ResponseHeaders{ContentDisposition: `attachment; filename="` + name + `"`}}, nil
}

// receiptPDF renders a receipt. It returns the PDF and its file name, or a problem to send, or an error.
func (h *Handler) receiptPDF(ctx context.Context, receiptID string) ([]byte, string, *feeFail, error) {
	if h.feeCollection == nil {
		return nil, "", nil, errNotConfigured
	}
	r, err := h.feeCollection.Receipt(ctx, receiptID)
	if f, ok := failCollection(err); ok {
		return nil, "", &f, nil
	}
	if err != nil {
		return nil, "", nil, err
	}
	return renderReceipt(r)
}

// renderReceipt draws a receipt as a PDF and names the file; text the fonts cannot draw is a 422 problem.
func renderReceipt(r feecollection.Receipt) ([]byte, string, *feeFail, error) {
	rows := []pdf.Row{{Label: "Student", Value: r.StudentName}, {Label: "Registration code", Value: r.RegistrationCode},
		{Label: "Class", Value: strings.TrimSpace(r.ClassName + " " + r.SectionName)}, {Label: "Fee schedule", Value: r.ScheduleName + " (" + r.YearName + ")"}}
	for _, l := range r.Lines {
		rows = append(rows, pdf.Row{Label: l.Label, Value: rupeesText(l.Amount)})
	}
	rows = append(rows, pdf.Row{Label: "Total paid", Value: rupeesText(r.Amount)}, pdf.Row{Label: "Paid by", Value: strings.ToUpper(r.Method)})
	if r.Reference != nil {
		rows = append(rows, pdf.Row{Label: "Reference", Value: *r.Reference})
	}
	issued, _ := time.Parse("2006-01-02", r.PaidOn)
	doc := pdf.Certificate{Institute: r.SchoolName, Title: "Fee Receipt", Number: r.Number, IssuedOn: issued, Rows: rows,
		Notes: []string{"This receipt is generated by the school's system and is valid without a signature."}, Signatory: "Cashier"}
	if fields := unsupportedFields(doc); len(fields) > 0 {
		f := feeFail(problemBody(http.StatusUnprocessableEntity, "pdf_unsupported_text",
			"The PDF cannot show these fields correctly: "+strings.Join(fields, ", ")+". Use the on-screen receipt or print it from the browser."))
		return nil, "", &f, nil
	}
	data, err := pdf.Render(doc)
	if err != nil {
		return nil, "", nil, err
	}
	return data, "receipt-" + fileSafe(r.Number) + ".pdf", nil, nil
}
