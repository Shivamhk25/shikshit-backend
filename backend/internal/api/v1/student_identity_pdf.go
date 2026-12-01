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
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stu/identity"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/pdf"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// identityPdfFail answers GetStudentIdentityCardPdf with a problem body (the 422 case).
type identityPdfFail gen.Problem

func (f identityPdfFail) VisitGetStudentIdentityCardPdfResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(f.Status)
	return json.NewEncoder(w).Encode(f)
}

// GetStudentIdentityCardPdf implements GET /student-identity/{studentId}/card.pdf. It reads through the same audited
// service call as the JSON card, so permission, class-section scope, contact masking and the audit entry are the same.
// The file name is the registration code (never the student's name) and nothing personal is logged.
func (h *Handler) GetStudentIdentityCardPdf(ctx context.Context, req gen.GetStudentIdentityCardPdfRequestObject) (gen.GetStudentIdentityCardPdfResponseObject, error) {
	if h.studentIdentity == nil {
		return nil, errNotConfigured
	}
	contacts := false
	if a, ok := AccessFrom(ctx); ok {
		contacts = a.Effective.Can(contactsPermission)
	}
	c, err := h.studentIdentity.Get(ctx, actorFrom(ctx), req.StudentId.String(), contacts)
	if errors.Is(err, resource.ErrNotFound) {
		return gen.GetStudentIdentityCardPdf404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: photoNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	doc := identityCardDoc(c)
	if fields := unsupportedFields(doc); len(fields) > 0 {
		return identityPdfFail(problemBody(http.StatusUnprocessableEntity, "pdf_unsupported_text",
			"The PDF cannot show these fields correctly: "+strings.Join(fields, ", ")+
				". Use the on-screen card or the print view, or correct the text to Latin letters.")), nil
	}
	name := fileSafe(c.RegistrationCode)
	if name == "" {
		name = "card"
	}
	data, err := pdf.Render(doc)
	if err != nil {
		return nil, err
	}
	return gen.GetStudentIdentityCardPdf200ApplicationpdfResponse{
		Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetStudentIdentityCardPdf200ResponseHeaders{ContentDisposition: `attachment; filename="id-card-` + name + `.pdf"`},
	}, nil
}

// identityCardDoc lays the card's printed fields out as an A4 sheet. Empty values are skipped by the renderer, so a
// masked emergency phone simply does not appear.
func identityCardDoc(c identity.Card) pdf.Certificate {
	day := func(s string) string {
		if t, err := time.Parse("2006-01-02", s); err == nil {
			return t.Format("02 Jan 2006")
		}
		return s
	}
	i := c.IDCard
	valid := ""
	if i.ValidUntil != nil {
		valid = day(*i.ValidUntil)
	}
	return pdf.Certificate{
		Institute: i.InstituteName, Title: "Student ID Card", Number: i.RegistrationCode,
		IssuedOn: time.Now().In(time.FixedZone("IST", 5*3600+1800)),
		Rows: []pdf.Row{
			{Label: "Name of student", Value: i.StudentName},
			{Label: "Registration no.", Value: i.RegistrationCode},
			{Label: "Class and section", Value: derefString(i.ClassSection)},
			{Label: "Roll no.", Value: derefString(i.RollNumber)},
			{Label: "Date of birth", Value: day(i.DateOfBirth)},
			{Label: "Academic year", Value: derefString(i.AcademicYear)},
			{Label: "Valid until", Value: valid},
			{Label: "Parent / guardian", Value: derefString(i.PrimaryGuardianName)},
			{Label: "Emergency phone", Value: derefString(i.EmergencyPhone)},
		},
		Signatory: "Principal",
	}
}
