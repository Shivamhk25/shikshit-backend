package leave

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/approvals"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
)

// Register adds the "student.leave" workflow type to the registry the approval service uses. Call it once at
// start-up, with the same registry the Service's Approvals field holds.
func Register(reg *approvals.Registry) error {
	return reg.Register(approvals.Type{
		Key: TypeKey, Title: "Leave request",
		Steps:       []approvals.Step{{Name: "Approval", Permission: DecidePermission}},
		Scope:       scopeOf,
		OnApproved:  settle(StatusApproved, "excused"),
		OnRejected:  settle(StatusRejected, "not_excused"),
		OnCancelled: settle(StatusWithdrawn, ""),
	})
}

// scopeOf names the class section the child sits in on the first day away (else in the current year, else the
// latest year), so that a holder of att.student_absences.edit on that section may decide, and a school-wide holder
// any. A child in no class section gets a scope no section grant matches: only school-wide approvers decide it.
func scopeOf(ctx context.Context, tx pgx.Tx, subjectID string) (string, string, error) {
	var mapping *string
	err := tx.QueryRow(ctx, `SELECT (SELECT m.id::text FROM student_enrollments e
			JOIN academic_years y ON y.tenant_id = e.tenant_id AND y.id = e.year_id AND y.deleted_at IS NULL
			JOIN class_section_mappings m ON m.tenant_id = e.tenant_id AND m.year_id = e.year_id AND m.class_id = e.class_id AND m.section_id = e.section_id AND m.deleted_at IS NULL
			WHERE e.tenant_id = l.tenant_id AND e.student_id = l.student_id AND e.status = 'enrolled' AND e.deleted_at IS NULL
			ORDER BY (l.first_day_away BETWEEN y.start_date AND y.end_date) DESC, y.is_current DESC, y.start_date DESC, e.created_at DESC LIMIT 1)
		FROM student_leave_requests l WHERE l.id::text = $1`, subjectID).Scan(&mapping)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if mapping == nil {
		return "student_leave_request", subjectID, nil
	}
	return "class_section", *mapping, nil
}

// settle moves a pending request to status inside the deciding transaction, with the decider's comment as the note,
// and moves its absence report to stage, or removes the report when stage is empty (withdrawn). A request no longer
// pending is left alone, so a hook that runs twice writes nothing.
func settle(status, stage string) approvals.Hook {
	return func(ctx context.Context, tx pgx.Tx, actor audit.Actor, r approvals.Request) error {
		var reportID string
		err := tx.QueryRow(ctx, `UPDATE student_leave_requests SET status = $2, decided_at = now(), decided_by = $3::uuid,
				decision_note = (SELECT NULLIF(btrim(e.comment), '') FROM approval_events e WHERE e.request_id = $4::uuid AND e.action IN ('approved', 'rejected')
					ORDER BY e.created_at DESC LIMIT 1)
			WHERE id::text = $1 AND status = 'pending' AND deleted_at IS NULL RETURNING absence_report_id::text`,
			r.SubjectID, status, actor.UserID, r.ID).Scan(&reportID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		action, after := "student_absences.update", map[string]any{"stage": stage, "leaveRequestId": r.SubjectID}
		if stage == "" {
			_, err = tx.Exec(ctx, `UPDATE student_absence_reports SET deleted_at = now(), updated_by = $2::uuid WHERE id = $1::uuid AND deleted_at IS NULL`, reportID, actor.UserID)
			action, after = "student_absences.delete", map[string]any{"leaveRequestId": r.SubjectID}
		} else {
			_, err = tx.Exec(ctx, `UPDATE student_absence_reports SET stage = $2, updated_by = $3::uuid WHERE id = $1::uuid AND deleted_at IS NULL`, reportID, stage, actor.UserID)
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, actor, audit.Entry{Action: action, ResourceType: "student_absence", ResourceID: reportID, After: after}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Entry{Action: "slf.leave_requests." + status, ResourceType: "student_leave_request", ResourceID: r.SubjectID,
			Before: map[string]any{"status": StatusPending}, After: map[string]any{"status": status, "approvalRequestId": r.ID}})
	}
}
