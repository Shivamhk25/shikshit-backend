// Package dutyassignments implements ACA-19 Duty Assignments: one staff member on one duty on one day. Assignments are
// entered by hand or generated from a duty roster (ACA-09, package dutyrosters); a change or delete made through this
// API marks a generated one edited_by_hand so regenerating the roster leaves it alone. The only personal data is the link to the staff
// user, shown by display name, the same name GET /colleagues offers any staff member, so reads are not audited
// (decision 0009 audits reads of student, guardian and user records).
package dutyassignments

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutytypes"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/colleagues"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scope"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the assignment does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Statuses are set by hand by the school.
var Statuses = []string{"scheduled", "done", "missed", "cancelled"}

// Assignment is a duty assignment as the API shows it.
type Assignment struct {
	ID           string    `json:"id"`
	DutyDate     string    `json:"dutyDate"`
	DutyTypeID   string    `json:"dutyTypeId"`
	DutyTypeName string    `json:"dutyTypeName"`
	StaffUserID  string    `json:"staffUserId"`
	StaffName    string    `json:"staffName"`
	StartTime    *string   `json:"startTime"`
	EndTime      *string   `json:"endTime"`
	Remarks      *string   `json:"remarks"`
	Status       string    `json:"status"`
	RosterID     *string   `json:"rosterId"`
	EditedByHand bool      `json:"editedByHand"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	DutyDate, DutyTypeID, StaffUserID string
	StartTime, EndTime, Remarks       *string
	Status                            string
}

// Filter narrows a list. FromDate and ToDate bound the duty date, both days included.
type Filter struct{ FromDate, ToDate, DutyTypeID, StaffUserID, RosterID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"dutyDate": "duty_date", "startTime": "start_time", "dutyTypeName": "duty_type_name", "staffName": "staff_name", "status": "status", "createdAt": "created_at"}

// DefaultSort lists the latest day first, then by start time and person.
const DefaultSort = "-dutyDate,startTime,staffName"

const (
	typeName  = `(SELECT t.name FROM duty_types t WHERE t.tenant_id = duty_assignments.tenant_id AND t.id = duty_assignments.duty_type_id)`
	staffName = `(SELECT u.display_name FROM users u WHERE u.tenant_id = duty_assignments.tenant_id AND u.id = duty_assignments.staff_user_id)`
	columns   = `id::text, duty_date::text, duty_type_id::text, ` + typeName + ` AS duty_type_name, staff_user_id::text, ` + staffName + ` AS staff_name,
	start_time, end_time, remarks, status, roster_id::text, edited_by_hand, created_at, updated_at`
)

func scan(r resource.Scanner) (Assignment, error) {
	var a Assignment
	err := r.Scan(&a.ID, &a.DutyDate, &a.DutyTypeID, &a.DutyTypeName, &a.StaffUserID, &a.StaffName, &a.StartTime, &a.EndTime, &a.Remarks, &a.Status, &a.RosterID, &a.EditedByHand, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

// Normalise trims, defaults and validates one assignment on its own; the duty type and the person are checked in Check.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.DutyDate, in.DutyTypeID, in.StaffUserID = strings.TrimSpace(in.DutyDate), strings.TrimSpace(in.DutyTypeID), strings.TrimSpace(in.StaffUserID)
	in.StartTime, in.EndTime, in.Remarks = crud.TrimPtr(in.StartTime), crud.TrimPtr(in.EndTime), crud.TrimPtr(in.Remarks)
	if in.Status == "" {
		in.Status = "scheduled"
	}
	if _, err := time.Parse(crud.DateLayout, in.DutyDate); err != nil {
		errs.Add("dutyDate", "invalid_date", "Enter a valid date.")
	}
	if in.DutyTypeID == "" {
		errs.Add("dutyTypeId", "required", "Choose a duty type.")
	}
	if in.StaffUserID == "" {
		errs.Add("staffUserId", "required", "Choose who is on duty.")
	}
	dutytypes.CheckTimes(&errs, in.StartTime, in.EndTime)
	errs.Optional("remarks", "remarks", in.Remarks, 500)
	errs.Choice("status", in.Status, Statuses...)
	return in, errs.OrNil()
}

var spec = resource.Spec[Assignment, Input]{
	Table: "duty_assignments", Action: "duty_assignments", ResourceType: "duty_assignment",
	Columns: columns, Scan: scan, ID: func(a Assignment) string { return a.ID },
	WriteColumns: []string{"duty_date", "duty_type_id", "staff_user_id", "start_time", "end_time", "remarks", "status"},
	Args: func(in Input) []any {
		return []any{in.DutyDate, in.DutyTypeID, in.StaffUserID, in.StartTime, in.EndTime, in.Remarks, in.Status}
	},
	SearchColumns: []string{staffName, typeName, "remarks"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// the duty type must be usable and the person an active staff member (a colleague), unless the assignment already
	// has them: an old assignment stays editable after its type is retired or its person leaves
	Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
		var fe crud.FieldErrors
		var keepType, keepStaff bool
		if id != "" {
			// a person changing a roster-generated assignment takes it out of the roster's hands; this runs in the
			// update's own transaction, so a refused update leaves the flag as it was
			if _, err := tx.Exec(ctx, `UPDATE duty_assignments SET edited_by_hand = true WHERE id::text = $1 AND roster_id IS NOT NULL AND NOT edited_by_hand`, id); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT duty_type_id::text = $2, staff_user_id::text = $3 FROM duty_assignments WHERE id::text = $1`,
				id, in.DutyTypeID, in.StaffUserID).Scan(&keepType, &keepStaff); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if err := dutytypes.Usable(ctx, tx, &fe, "dutyTypeId", in.DutyTypeID, keepType); err != nil {
			return err
		}
		if !keepStaff {
			ok, err := colleagues.Is(ctx, tx, in.StaffUserID)
			if err != nil {
				return err
			}
			if !ok {
				fe.Add("staffUserId", "not_found", "This person is not an active staff member of this institute.")
			}
		}
		// the person's staff type must fit the duty type, checked when either is newly set (an old assignment stays
		// editable after the person's type changes)
		if (!keepStaff || !keepType) && len(fe) == 0 {
			if err := dutytypes.StaffMatches(ctx, tx, &fe, "staffUserId", in.DutyTypeID, in.StaffUserID); err != nil {
				return err
			}
		}
		return fe.OrNil()
	},
	Constraints: map[string]crud.FieldError{
		"duty_assignments_tenant_id_duty_type_id_fkey":  {Field: "dutyTypeId", Code: "not_found", Message: "This duty type does not exist."},
		"duty_assignments_tenant_id_staff_user_id_fkey": {Field: "staffUserId", Code: "not_found", Message: "This person is not a staff member of this institute."},
	},
}

// Service reads and writes duty assignments.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Assignment, Input] {
	return resource.Store[Assignment, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of assignments.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Assignment], error) {
	var conds []resource.Cond
	for _, c := range []struct{ sql, v string }{
		{"duty_date >= ?::date", f.FromDate}, {"duty_date <= ?::date", f.ToDate},
		{"duty_type_id::text = ?", f.DutyTypeID}, {"staff_user_id::text = ?", f.StaffUserID}, {"roster_id::text = ?", f.RosterID}, {"status = ?", f.Status},
	} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.sql, Args: []any{c.v}})
		}
	}
	if who, ok := scope.OwnRecords(ctx); ok {
		conds = append(conds, resource.Cond{SQL: "staff_user_id::text = ?", Args: []any{who}})
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one assignment. A caller limited to their own records gets "not found" for anyone else's, so its
// existence is not revealed.
func (s Service) Get(ctx context.Context, id string) (Assignment, error) {
	a, err := s.store().Get(ctx, id)
	if who, ok := scope.OwnRecords(ctx); ok && err == nil && a.StaffUserID != who {
		return Assignment{}, resource.ErrNotFound
	}
	return a, err
}

// Create adds an assignment.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Assignment, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces an assignment's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Assignment, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes an assignment. A roster-generated one is first marked edited by hand, so the roster does not
// create it again.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE duty_assignments SET edited_by_hand = true WHERE id::text = $1 AND roster_id IS NOT NULL AND deleted_at IS NULL`, id); err != nil {
			return err
		}
		return s.store().DeleteIn(ctx, tx, a, id)
	})
}
