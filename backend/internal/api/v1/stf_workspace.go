package apiv1

// The staff workspace (STF-01): written by hand. The middleware checks stf.my_workspace.view (403). Which cards are
// filled follows the caller's own permissions and the institute's modules, read from the access the middleware
// resolved; a card the caller may not see is null.

import (
	"context"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/stf/workspace"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
)

// WorkspaceService reads the staff workspace (workspace.Service satisfies it).
type WorkspaceService interface {
	Today() string
	Sections(ctx context.Context, userID, day string) ([]workspace.Section, error)
	AbsencesThisWeek(ctx context.Context, sectionIDs []string, day string) (int, error)
}

// WithWorkspace enables GET /me/workspace. Without it the operation answers 501.
func WithWorkspace(s WorkspaceService) Option { return func(h *Handler) { h.workspace = s } }

// GetMyWorkspace implements GET /me/workspace.
func (h *Handler) GetMyWorkspace(ctx context.Context, _ gen.GetMyWorkspaceRequestObject) (gen.GetMyWorkspaceResponseObject, error) {
	if h.workspace == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	a, resolved := AccessFrom(ctx)
	if !ok || !resolved {
		return gen.GetMyWorkspace401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	on := func(module, permission string) bool {
		return contains(a.Modules, module) && (permission == "" || a.Effective.Can(permission))
	}
	day := h.workspace.Today()
	out := gen.MyWorkspace{Date: apiDate(day)}

	showSections, showAbsences := on("att", "att.capture_attendance.view"), on("att", "att.student_absences.view")
	if showSections || showAbsences {
		list, err := h.workspace.Sections(ctx, uid, day)
		if err != nil {
			return nil, err
		}
		if showSections {
			sections := make([]gen.MyWorkspaceSection, len(list))
			for i, x := range list {
				sections[i] = gen.MyWorkspaceSection{ClassSectionId: mustUUID(x.ID), Name: x.Name, Students: x.Students, AttendanceMarked: x.AttendanceMarked}
			}
			out.Sections = &sections
		}
		if showAbsences {
			ids := make([]string, len(list))
			for i, x := range list {
				ids[i] = x.ID
			}
			n, err := h.workspace.AbsencesThisWeek(ctx, ids, day)
			if err != nil {
				return nil, err
			}
			out.AbsenceReports = &gen.MyWorkspaceAbsences{ThisWeek: n}
		}
	}
	if h.approvals != nil && on("wfl", "") {
		// what /approvals/mine?status=pending counts: the caller's own requests still waiting for a decision
		p, err := h.approvals.Mine(ctx, uid, approvals.StatusPending, 1, 1)
		if err != nil {
			return nil, err
		}
		out.ApprovalsWaiting = &p.Total
	}
	if h.notifications != nil {
		in, err := h.notifications.List(ctx, uid, 1, 3, false)
		if err != nil {
			return nil, err
		}
		out.Notices = &gen.MyTodayNotices{Unread: in.UnreadCount, Latest: make([]gen.MyTodayNotice, len(in.Items))}
		for i, n := range in.Items {
			out.Notices.Latest[i] = gen.MyTodayNotice{Id: mustUUID(n.ID), Title: n.Title, CreatedAt: n.CreatedAt}
		}
	}
	return gen.GetMyWorkspace200JSONResponse(out), nil
}
