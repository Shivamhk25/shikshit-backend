package apiv1

import (
	"context"
	"errors"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/teachers"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

// TeacherContactService reads a teacher's personal contact details and audits the read (teachers.Service satisfies it).
type TeacherContactService interface {
	Contact(ctx context.Context, a audit.Actor, id string) (teachers.Contact, error)
}

// WithTeacherContacts enables GET /teachers/{teacherId}/contact (ACA-23).
func WithTeacherContacts(s TeacherContactService) Option {
	return func(h *Handler) { h.teacherContacts = s }
}

// GetTeacherContact implements GET /teachers/{teacherId}/contact.
func (h *Handler) GetTeacherContact(ctx context.Context, req gen.GetTeacherContactRequestObject) (gen.GetTeacherContactResponseObject, error) {
	if h.teacherContacts == nil {
		return nil, errNotConfigured
	}
	c, err := h.teacherContacts.Contact(ctx, actorFrom(ctx), req.TeacherId.String())
	if errors.Is(err, resource.ErrNotFound) {
		return gen.GetTeacherContact404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: photoNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetTeacherContact200JSONResponse{TeacherId: mustUUID(c.TeacherID), PersonalPhone: c.PersonalPhone, PersonalEmail: c.PersonalEmail}, nil
}
