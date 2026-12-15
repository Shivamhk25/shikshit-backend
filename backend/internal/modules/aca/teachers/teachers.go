// Package teachers implements ACA-23 Teachers: the teaching record of a staff user. The person is the user (name,
// login, status); this package adds the school's teacher code, employee code, department label and qualification
// summary. Personal phone and email live on staff_profiles and are read only through Contact, which is audited.
package teachers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the teacher does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Teacher is a teaching record as the API shows it.
type Teacher struct {
	ID            string    `json:"id"`
	Code          string    `json:"code"`
	UserID        string    `json:"userId"`
	UserName      string    `json:"userName"`
	EmployeeCode  *string   `json:"employeeCode"`
	Department    *string   `json:"department"`
	Qualification *string   `json:"qualification"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// Input is what create and replace accept.
type Input struct {
	Code, UserID, Status                    string
	EmployeeCode, Department, Qualification *string
}

// Contact is the personal contact data of a teacher, from the staff profile. Fields are nil when never entered.
type Contact struct {
	TeacherID     string  `json:"teacherId"`
	PersonalPhone *string `json:"personalPhone"`
	PersonalEmail *string `json:"personalEmail"`
}

// Filter narrows a list.
type Filter struct{ UserID, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "employeeCode": "lower(employee_code)", "userName": "user_name", "department": "department", "status": "status", "createdAt": "created_at"}

// DefaultSort lists by teacher code.
const DefaultSort = "code"

const userName = `(SELECT u.display_name FROM users u WHERE u.tenant_id = teachers.tenant_id AND u.id = teachers.user_id)`

const columns = `id::text, code, user_id::text, ` + userName + ` AS user_name, employee_code, department, qualification, status, created_at, updated_at`

func scan(r resource.Scanner) (Teacher, error) {
	var t Teacher
	err := r.Scan(&t.ID, &t.Code, &t.UserID, &t.UserName, &t.EmployeeCode, &t.Department, &t.Qualification, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

// Normalise trims, defaults and validates.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.UserID = strings.TrimSpace(in.Code), strings.TrimSpace(in.UserID)
	in.EmployeeCode, in.Department, in.Qualification = crud.TrimPtr(in.EmployeeCode), crud.TrimPtr(in.Department), crud.TrimPtr(in.Qualification)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	refs.Require(&errs, "userId", "a staff account", in.UserID)
	errs.Optional("employeeCode", "employee code", in.EmployeeCode, 40)
	errs.Optional("department", "department", in.Department, 100)
	errs.Optional("qualification", "qualification", in.Qualification, 200)
	errs.Choice("status", in.Status, "active", "inactive")
	return in, errs.OrNil()
}

// check: the account must be a live, enabled staff user (not a student or guardian login).
func check(ctx context.Context, tx pgx.Tx, id string, in Input) error {
	var fe crud.FieldErrors
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE id::text = $1 AND deleted_at IS NULL AND status <> 'disabled'
		AND COALESCE(person_type, 'staff') = 'staff'`, in.UserID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		fe.Add("userId", "not_found", "This staff account does not exist, or it is disabled.")
	}
	return fe.OrNil()
}

var spec = resource.Spec[Teacher, Input]{
	Table: "teachers", Action: "teachers", ResourceType: "teacher",
	Columns: columns, Scan: scan, ID: func(t Teacher) string { return t.ID },
	WriteColumns: []string{"code", "user_id", "employee_code", "department", "qualification", "status"},
	Args: func(in Input) []any {
		return []any{in.Code, in.UserID, in.EmployeeCode, in.Department, in.Qualification, in.Status}
	},
	SearchColumns: []string{"code", "employee_code", "department", userName},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	Check:     check,
	Constraints: map[string]crud.FieldError{
		"teachers_tenant_code_uq":         {Field: "code", Code: "duplicate", Message: "Another teacher already uses this code."},
		"teachers_tenant_user_uq":         {Field: "userId", Code: "duplicate", Message: "This account already has a teaching record."},
		"teachers_tenant_employee_uq":     {Field: "employeeCode", Code: "duplicate", Message: "Another teacher already uses this employee code."},
		"teachers_tenant_id_user_id_fkey": {Field: "userId", Code: "not_found", Message: "This staff account does not exist."},
	},
}

// Service reads and writes teachers.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Teacher, Input] {
	return resource.Store[Teacher, Input]{DB: s.DB, Spec: spec}
}

// List returns one page of teachers.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Teacher], error) {
	var conds []resource.Cond
	for _, c := range []struct{ sql, v string }{{"user_id::text = ?", f.UserID}, {"status = ?", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.sql, Args: []any{c.v}})
		}
	}
	return s.store().List(ctx, q, conds...)
}

// Get returns one teacher.
func (s Service) Get(ctx context.Context, id string) (Teacher, error) { return s.store().Get(ctx, id) }

// Create adds a teacher.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Teacher, error) {
	return s.store().Create(ctx, a, in)
}

// Update replaces a teacher's fields.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Teacher, error) {
	return s.store().Update(ctx, a, id, in)
}

// Delete soft-deletes a teacher.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return s.store().Delete(ctx, a, id)
}

// Contact returns the teacher's personal phone and email and records the read in the audit trail (the entry names the
// teacher, never the values). A teacher with no staff profile has empty fields.
func (s Service) Contact(ctx context.Context, a audit.Actor, id string) (Contact, error) {
	out := Contact{TeacherID: id}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var uid string
		if err := tx.QueryRow(ctx, `SELECT user_id::text FROM teachers WHERE id::text = $1 AND deleted_at IS NULL`, id).Scan(&uid); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		err := tx.QueryRow(ctx, `SELECT personal_phone, personal_email FROM staff_profiles WHERE user_id = $1::uuid AND deleted_at IS NULL`, uid).Scan(&out.PersonalPhone, &out.PersonalEmail)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "teachers.contact_view", ResourceType: "teacher", ResourceID: id}); err != nil {
			return err
		}
		// Personal contact data is sensitive: the read also goes to data_access_log (field names, never values).
		return audit.RecordRead(ctx, tx, a, audit.Read{ResourceType: "teacher", ResourceID: id, Fields: []string{"personal_phone", "personal_email"}, Purpose: "teacher contact view"})
	})
	return out, err
}
