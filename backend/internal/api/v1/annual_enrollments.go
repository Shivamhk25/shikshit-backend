package apiv1

import (
	"context"
	"errors"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/adm/annualenrollments"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
)

// AnnualEnrollmentService is what the annual enrollment operations need (annualenrollments.Service satisfies it).
type AnnualEnrollmentService interface {
	List(ctx context.Context, actor audit.Actor, q crud.ListQuery, f annualenrollments.Filter) (crud.Page[annualenrollments.Row], error)
	Counts(ctx context.Context, yearID string) (annualenrollments.Counts, error)
}

// WithAnnualEnrollments enables the /annual-enrollments operations. Without it they answer 501.
func WithAnnualEnrollments(s AnnualEnrollmentService) Option {
	return func(h *Handler) { h.annualEnrollments = s }
}

// ListAnnualEnrollments implements GET /annual-enrollments (adm.annual_enrollments.view, tenant-wide only).
func (h *Handler) ListAnnualEnrollments(ctx context.Context, req gen.ListAnnualEnrollmentsRequestObject) (gen.ListAnnualEnrollmentsResponseObject, error) {
	if h.annualEnrollments == nil {
		return nil, errNotConfigured
	}
	bad := func(fe crud.FieldErrors) (gen.ListAnnualEnrollmentsResponseObject, error) {
		return gen.ListAnnualEnrollments400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, annualenrollments.SortKeys, annualenrollments.DefaultSort)
	if qerr != nil {
		return bad(qerr)
	}
	f := annualenrollments.Filter{YearID: req.Params.YearId.String()}
	if p := uuidStrPtr(req.Params.ClassId); p != nil {
		f.ClassID = *p
	}
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
	}
	var ferr crud.FieldErrors
	oneOf(&ferr, "status", f.Status, annualenrollments.Statuses...)
	if len(ferr) > 0 {
		return bad(ferr)
	}
	p, err := h.annualEnrollments.List(ctx, actorFrom(ctx), q, f)
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return bad(fe)
	}
	if err != nil {
		return nil, err
	}
	out := gen.AnnualEnrollmentPage{Items: make([]gen.AnnualEnrollment, len(p.Items)), Page: gen.PageInfo{Number: p.Page, Size: p.Size, Total: p.Total}}
	for i, r := range p.Items {
		out.Items[i] = gen.AnnualEnrollment{
			StudentId: mustUUID(r.StudentID), RegistrationCode: r.RegistrationCode, StudentName: r.StudentName, Status: gen.AnnualEnrollmentStatus(r.Status),
			EnrollmentId: uuidPtr(r.EnrollmentID), ClassId: uuidPtr(r.ClassID), ClassName: r.ClassName, SectionId: uuidPtr(r.SectionID),
			SectionName: r.SectionName, RollNumber: r.RollNumber, EnrollmentDate: apiDatePtr(r.EnrollmentDate),
		}
	}
	return gen.ListAnnualEnrollments200JSONResponse(out), nil
}

// GetAnnualEnrollmentSummary implements GET /annual-enrollments/summary. Counts only, so not audited.
func (h *Handler) GetAnnualEnrollmentSummary(ctx context.Context, req gen.GetAnnualEnrollmentSummaryRequestObject) (gen.GetAnnualEnrollmentSummaryResponseObject, error) {
	if h.annualEnrollments == nil {
		return nil, errNotConfigured
	}
	c, err := h.annualEnrollments.Counts(ctx, req.Params.YearId.String())
	var fe crud.FieldErrors
	if errors.As(err, &fe) {
		return gen.GetAnnualEnrollmentSummary400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(fe))}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetAnnualEnrollmentSummary200JSONResponse(gen.AnnualEnrollmentSummary{Total: c.Total, Enrolled: c.Enrolled, Withdrawn: c.Withdrawn, Completed: c.Completed, NotEnrolled: c.NotEnrolled}), nil
}
