package apiv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/crt/certificates"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/pdf"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// CertificateService is what the certificate operations need (certificates.Service satisfies it).
type CertificateService interface {
	List(ctx context.Context, a audit.Actor, q crud.ListQuery, f certificates.Filter) (crud.Page[certificates.Certificate], error)
	View(ctx context.Context, a audit.Actor, id string) (certificates.Detail, error)
	Issue(ctx context.Context, a audit.Actor, in certificates.Input) (certificates.Detail, error)
	Print(ctx context.Context, a audit.Actor, id string, copies int) (certificates.Certificate, error)
	Revoke(ctx context.Context, a audit.Actor, id, reason string) (certificates.Certificate, error)
	Document(ctx context.Context, a audit.Actor, id string) (certificates.Document, error)
}

// WithCertificates enables the /certificates operations.
func WithCertificates(s CertificateService) Option {
	return func(h *Handler) { h.certificates = s }
}

func init() {
	for op, perm := range map[string]string{
		"ListCertificates": "crt.certificates.view", "GetCertificate": "crt.certificates.view", "GetCertificatePdf": "crt.certificates.view",
		"IssueCertificate": "crt.certificates.create", "RecordCertificatePrint": "crt.certificates.edit", "RevokeCertificate": "crt.certificates.delete",
	} {
		operationAccess[op] = struct{ Permission, Module string }{perm, "crt"}
		// a child's name, birth date, class and parents: not for platform staff on a read-only support visit
		documentOperations[op] = true
	}
}

// certFail is the error answer shared by the certificate operations.
type certFail gen.Problem

func (f certFail) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}
func (f certFail) VisitListCertificatesResponse(w http.ResponseWriter) error { return f.write(w) }
func (f certFail) VisitIssueCertificateResponse(w http.ResponseWriter) error { return f.write(w) }
func (f certFail) VisitGetCertificateResponse(w http.ResponseWriter) error   { return f.write(w) }
func (f certFail) VisitGetCertificatePdfResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f certFail) VisitRecordCertificatePrintResponse(w http.ResponseWriter) error {
	return f.write(w)
}
func (f certFail) VisitRevokeCertificateResponse(w http.ResponseWriter) error { return f.write(w) }

// failCertificate turns a service error into its problem answer; unknown errors come back as ok=false.
func failCertificate(err error) (certFail, bool) {
	var fe crud.FieldErrors
	var ce certificates.ConflictError
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return certFail(problemBody(http.StatusNotFound, "not_found", "")), true
	case errors.As(err, &fe):
		return certFail(validationProblem(fe)), true
	case errors.As(err, &ce):
		return certFail(problemBody(http.StatusConflict, ce.Code, ce.Message)), true
	}
	return certFail{}, false
}

func toGenCertificate(c certificates.Certificate) gen.Certificate {
	return gen.Certificate{
		Id: mustUUID(c.ID), Number: c.Number,
		Template: gen.CertificateTemplateRef{Id: mustUUID(c.Template.ID), Code: c.Template.Code, Title: c.Template.Title},
		Student:  gen.CertificateStudentRef{Id: mustUUID(c.Student.ID), Name: c.Student.Name, Code: c.Student.Code},
		IssuedOn: apiDate(c.IssuedOn), Remarks: c.Remarks, Status: gen.CertificateStatus(c.Status), RevokedAt: c.RevokedAt, RevokeReason: c.RevokeReason,
		PrintCount: c.PrintCount, CopiesPrinted: c.CopiesPrinted, LastPrintedAt: c.LastPrintedAt, CreatedAt: c.CreatedAt,
	}
}

func toGenCertificateDetail(d certificates.Detail) gen.CertificateDetail {
	c := toGenCertificate(d.Certificate)
	return gen.CertificateDetail{
		Id: c.Id, Number: c.Number, Template: c.Template, Student: c.Student, IssuedOn: c.IssuedOn, Remarks: c.Remarks, Status: c.Status,
		RevokedAt: c.RevokedAt, RevokeReason: c.RevokeReason, PrintCount: c.PrintCount, CopiesPrinted: c.CopiesPrinted,
		LastPrintedAt: c.LastPrintedAt, CreatedAt: c.CreatedAt, Salutation: d.Salutation, Body: d.Body, SignedBy: d.SignedBy,
	}
}

func (h *Handler) certificatesReady() error {
	if h.certificates == nil {
		return errNotConfigured
	}
	return nil
}

// ListCertificates implements GET /certificates.
func (h *Handler) ListCertificates(ctx context.Context, req gen.ListCertificatesRequestObject) (gen.ListCertificatesResponseObject, error) {
	if err := h.certificatesReady(); err != nil {
		return nil, err
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, certificates.SortKeys, certificates.DefaultSort)
	if qerr != nil {
		return certFail(validationProblem(qerr)), nil
	}
	var f certificates.Filter
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
		var fe crud.FieldErrors
		oneOf(&fe, "status", f.Status, certificates.StatusIssued, certificates.StatusRevoked)
		if len(fe) > 0 {
			return certFail(validationProblem(fe)), nil
		}
	}
	f.TemplateID, f.StudentID = derefString(uuidStrPtr(req.Params.TemplateId)), derefString(uuidStrPtr(req.Params.StudentId))
	p, err := h.certificates.List(ctx, actorFrom(ctx), q, f)
	if err != nil {
		return nil, err
	}
	out := gen.CertificatePage{Items: make([]gen.Certificate, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, it := range p.Items {
		out.Items[i] = toGenCertificate(it)
	}
	return gen.ListCertificates200JSONResponse(out), nil
}

// IssueCertificate implements POST /certificates.
func (h *Handler) IssueCertificate(ctx context.Context, req gen.IssueCertificateRequestObject) (gen.IssueCertificateResponseObject, error) {
	if err := h.certificatesReady(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return certFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	b := req.Body
	d, err := h.certificates.Issue(ctx, actorFrom(ctx), certificates.Input{StudentID: b.StudentId.String(), TemplateID: b.TemplateId.String(), IssuedOn: domainDatePtr(b.IssuedOn), Remarks: b.Remarks})
	if f, ok := failCertificate(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.IssueCertificate201JSONResponse(toGenCertificateDetail(d)), nil
}

// GetCertificate implements GET /certificates/{certificateId}.
func (h *Handler) GetCertificate(ctx context.Context, req gen.GetCertificateRequestObject) (gen.GetCertificateResponseObject, error) {
	if err := h.certificatesReady(); err != nil {
		return nil, err
	}
	d, err := h.certificates.View(ctx, actorFrom(ctx), req.CertificateId.String())
	if f, ok := failCertificate(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetCertificate200JSONResponse(toGenCertificateDetail(d)), nil
}

// RecordCertificatePrint implements POST /certificates/{certificateId}/prints.
func (h *Handler) RecordCertificatePrint(ctx context.Context, req gen.RecordCertificatePrintRequestObject) (gen.RecordCertificatePrintResponseObject, error) {
	if err := h.certificatesReady(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return certFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	c, err := h.certificates.Print(ctx, actorFrom(ctx), req.CertificateId.String(), req.Body.Copies)
	if f, ok := failCertificate(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.RecordCertificatePrint200JSONResponse(toGenCertificate(c)), nil
}

// RevokeCertificate implements POST /certificates/{certificateId}/revoke.
func (h *Handler) RevokeCertificate(ctx context.Context, req gen.RevokeCertificateRequestObject) (gen.RevokeCertificateResponseObject, error) {
	if err := h.certificatesReady(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return certFail(problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")), nil
	}
	c, err := h.certificates.Revoke(ctx, actorFrom(ctx), req.CertificateId.String(), req.Body.Reason)
	if f, ok := failCertificate(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.RevokeCertificate200JSONResponse(toGenCertificate(c)), nil
}

// GetCertificatePdf implements GET /certificates/{certificateId}/certificate.pdf. The text is the saved snapshot, so
// the PDF of a certificate is the same on every download. The file name is the number, never the student's name.
func (h *Handler) GetCertificatePdf(ctx context.Context, req gen.GetCertificatePdfRequestObject) (gen.GetCertificatePdfResponseObject, error) {
	if err := h.certificatesReady(); err != nil {
		return nil, err
	}
	d, err := h.certificates.Document(ctx, actorFrom(ctx), req.CertificateId.String())
	if f, ok := failCertificate(err); ok {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	doc := certificateDoc(d)
	if parts := certificateUnsupported(doc); len(parts) > 0 {
		return certFail(problemBody(http.StatusUnprocessableEntity, "pdf_unsupported_text",
			"The PDF cannot show these parts correctly: "+strings.Join(parts, ", ")+". Use the on-screen certificate, or correct the text to Latin letters.")), nil
	}
	data, err := pdf.Render(doc)
	if err != nil {
		return nil, err
	}
	return gen.GetCertificatePdf200ApplicationpdfResponse{
		Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetCertificatePdf200ResponseHeaders{ContentDisposition: `attachment; filename="certificate-` + fileSafe(d.Number) + `.pdf"`},
	}, nil
}

// certificateUnsupported names the parts holding characters no embedded font can draw (Latin-only for now, A-28).
// It returns labels only, never the text, so nothing personal reaches the response or a log.
func certificateUnsupported(doc pdf.Certificate) []string {
	var out []string
	for _, p := range []struct {
		label string
		c     pdf.Certificate
	}{
		{"School name", pdf.Certificate{Institute: doc.Institute}}, {"Certificate title", pdf.Certificate{Title: doc.Title}},
		{"Salutation", pdf.Certificate{Intro: doc.Intro}}, {"Certificate text", pdf.Certificate{Notes: doc.Notes}},
		{"Signed by", pdf.Certificate{Signatory: doc.Signatory}},
	} {
		if len(pdf.Unsupported(p.c)) > 0 {
			out = append(out, p.label)
		}
	}
	return out
}

func certificateDoc(d certificates.Document) pdf.Certificate {
	issued, _ := time.Parse(crud.DateLayout, d.IssuedOn)
	var paras []string
	for _, p := range strings.Split(strings.ReplaceAll(d.Body, "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			paras = append(paras, p)
		}
	}
	signed := "Principal"
	if d.SignedBy != nil && strings.TrimSpace(*d.SignedBy) != "" {
		signed = *d.SignedBy
	}
	return pdf.Certificate{Institute: d.SchoolName, Title: d.Template.Title, Number: d.Number, IssuedOn: issued,
		Intro: derefString(d.Salutation), Notes: paras, Signatory: signed}
}
