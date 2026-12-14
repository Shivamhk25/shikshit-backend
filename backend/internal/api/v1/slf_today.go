package apiv1

// The Today view (SLF-02): written by hand. The middleware checks slf.today_view.view (403); the child rule is the
// self-service one (404 for any other student). Which cards are filled follows the caller's own permissions and the
// institute's modules, read from the access the middleware resolved; a card the caller may not see is null.

import (
	"context"
	"errors"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/selfservice"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/slf/today"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/authz"
)

// TodayService builds the Today view (*today.Service satisfies it).
type TodayService interface {
	Get(ctx context.Context, a audit.Actor, userID, studentID string, cards today.Cards) (today.View, error)
}

// WithToday enables GET /me/today. Without it the operation answers 501.
func WithToday(s TodayService) Option { return func(h *Handler) { h.today = s } }

// todayCards decides which cards the caller may see: a card needs its module on and, where it has one, the
// permission of the screen it summarises.
func todayCards(a authz.Access) today.Cards {
	on := func(module, permission string) bool {
		return contains(a.Modules, module) && (permission == "" || a.Effective.Can(permission))
	}
	return today.Cards{Attendance: on("att", "slf.attendance_calendar.view"), Fees: on("fee", "slf.fee_dues.view"),
		Notices: true, Events: on("aca", "")}
}

// GetMyToday implements GET /me/today.
func (h *Handler) GetMyToday(ctx context.Context, req gen.GetMyTodayRequestObject) (gen.GetMyTodayResponseObject, error) {
	if h.today == nil {
		return nil, errNotConfigured
	}
	uid, ok := signedIn(ctx)
	a, resolved := AccessFrom(ctx)
	if !ok || !resolved {
		return gen.GetMyToday401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(slfUnauthenticated())}, nil
	}
	sid := derefString(req.Params.StudentId)
	if sid == "" && a.PersonType != nil && *a.PersonType == "student" && a.PersonID != nil {
		sid = *a.PersonID // a student account's own record
	}
	if sid == "" {
		return gen.GetMyToday400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
			problemBody(http.StatusBadRequest, "validation_failed", "Choose a child (studentId)."))}, nil
	}
	v, err := h.today.Get(ctx, actorFrom(ctx), uid, sid, todayCards(a))
	switch {
	case errors.Is(err, selfservice.ErrNotFound):
		return gen.GetMyToday404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: slfNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetMyToday200JSONResponse(toGenToday(v)), nil
}

func toGenToday(v today.View) gen.MyToday {
	out := gen.MyToday{Date: apiDate(v.Date), Student: gen.MyTodayStudent{Id: mustUUID(v.Student.ID), Name: v.Student.Name, ClassName: v.Student.ClassName}}
	if x := v.Attendance; x != nil {
		out.Attendance = &gen.MyTodayAttendance{Status: gen.MyTodayAttendanceStatus(x.Status), Label: x.Label, Tone: gen.MyTodayAttendanceTone(x.Tone), Note: x.Note}
	}
	if x := v.Fees; x != nil {
		out.Fees = &gen.MyTodayFees{Currency: "INR", OverdueTotal: x.OverdueTotal}
		if d := x.NextDue; d != nil {
			out.Fees.NextDue = &gen.MyTodayDue{ScheduleName: d.ScheduleName, DueOn: apiDate(d.DueOn), Amount: d.Amount}
		}
	}
	if x := v.Notices; x != nil {
		out.Notices = &gen.MyTodayNotices{Unread: x.Unread, Latest: make([]gen.MyTodayNotice, len(x.Latest))}
		for i, n := range x.Latest {
			out.Notices.Latest[i] = gen.MyTodayNotice{Id: mustUUID(n.ID), Title: n.Title, CreatedAt: n.CreatedAt}
		}
	}
	if v.Events != nil {
		events := make([]gen.MyTodayEvent, len(*v.Events))
		for i, e := range *v.Events {
			events[i] = gen.MyTodayEvent{Date: openapi_types.Date{Time: e.Date}, Title: e.Title, Kind: gen.MyTodayEventKind(e.Kind)}
		}
		out.Events = &events
	}
	return out
}
