// Package entranceregistrations implements EXM-09 Entrance Exam Registrations: applicants (admission registrations,
// ADM-06) registered as candidates for an entrance exam (EXM-03), each with a roll number the database gives per exam.
// The applicant's name and class are read from the admission registration, so every read is audited like ADM-06 and
// the audit trail never holds the name or the search text. Attendance, marks and the result come with ATT-02 and EXM-04.
package entranceregistrations

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/refs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the registration does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// MaxBatch is the most applicants one request may register.
const MaxBatch = 200

// Statuses: a candidate is registered until withdrawn; a withdrawn candidate keeps the roll number and may be registered
// again (founder, A-35 c), with the same row and the same number.
const (
	StatusRegistered = "registered"
	StatusWithdrawn  = "withdrawn"
)

// ConflictError means the registration is not in a state that allows this; the API answers 409 with Code.
type ConflictError struct{ Code, Message string }

func (e ConflictError) Error() string { return "entranceregistrations: " + e.Message }

// Registration is a candidate as the API shows it.
type Registration struct {
	ID                    string     `json:"id"`
	EntranceExamID        string     `json:"entranceExamId"`
	EntranceExamCode      string     `json:"entranceExamCode"`
	EntranceExamTitle     string     `json:"entranceExamTitle"`
	ExamDate              string     `json:"examDate"`
	RollNumber            int        `json:"rollNumber"`
	StudentRegistrationID string     `json:"studentRegistrationId"`
	ApplicationNumber     string     `json:"applicationNumber"`
	ApplicantName         string     `json:"applicantName"`
	ClassID               string     `json:"classId"`
	ClassName             string     `json:"className"`
	Status                string     `json:"status"`
	WithdrawnAt           *time.Time `json:"withdrawnAt"`
	CreatedAt             time.Time  `json:"createdAt"`
	UpdatedAt             time.Time  `json:"updatedAt"`
}

// Filter narrows a list.
type Filter struct{ EntranceExamID, Status string }

const r = "entrance_exam_registrations"

func exam(col string) string {
	return `(SELECT e.` + col + ` FROM entrance_exams e WHERE e.tenant_id = ` + r + `.tenant_id AND e.id = ` + r + `.entrance_exam_id)`
}

func applicant(col string) string {
	return `(SELECT ` + col + ` FROM student_registrations g WHERE g.tenant_id = ` + r + `.tenant_id AND g.id = ` + r + `.student_registration_id)`
}

var applicantName = applicant("concat_ws(' ', g.first_name, g.middle_name, g.last_name)")

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"entranceExamCode": exam("code"), "rollNumber": "roll_number", "applicationNumber": applicant("g.application_number"),
	"applicant": "lower(" + applicantName + ")", "status": "status", "createdAt": "created_at"}

// DefaultSort lists by exam, then roll number.
const DefaultSort = "entranceExamCode,rollNumber"

var columns = `id::text, entrance_exam_id::text, ` + exam("code") + `, ` + exam("title") + `, ` + exam("exam_date::text") + `, roll_number,
	student_registration_id::text, ` + applicant("g.application_number") + `, ` + applicantName + `, ` + applicant("g.class_id::text") + `,
	(SELECT c.name FROM student_registrations g JOIN classes c ON c.tenant_id = g.tenant_id AND c.id = g.class_id
	  WHERE g.tenant_id = ` + r + `.tenant_id AND g.id = ` + r + `.student_registration_id),
	status, withdrawn_at, created_at, updated_at`

func scan(s resource.Scanner) (Registration, error) {
	var x Registration
	err := s.Scan(&x.ID, &x.EntranceExamID, &x.EntranceExamCode, &x.EntranceExamTitle, &x.ExamDate, &x.RollNumber, &x.StudentRegistrationID,
		&x.ApplicationNumber, &x.ApplicantName, &x.ClassID, &x.ClassName, &x.Status, &x.WithdrawnAt, &x.CreatedAt, &x.UpdatedAt)
	return x, err
}

// liveParents keeps out rows whose exam or admission registration was deleted (only possible once no candidate of
// theirs is still registered, see the delete checks of those resources).
var liveParents = resource.Cond{SQL: `EXISTS (SELECT 1 FROM entrance_exams e WHERE e.tenant_id = ` + r + `.tenant_id AND e.id = ` + r + `.entrance_exam_id AND e.deleted_at IS NULL)
	AND EXISTS (SELECT 1 FROM student_registrations g WHERE g.tenant_id = ` + r + `.tenant_id AND g.id = ` + r + `.student_registration_id AND g.deleted_at IS NULL)`}

var spec = resource.Spec[Registration, struct{}]{
	Table: r, Action: "entrance_exam_registrations", ResourceType: "entrance_exam_registration",
	Columns: columns, Scan: scan, ID: func(x Registration) string { return x.ID },
	SearchColumns: []string{"roll_number::text", exam("code"), applicant("g.application_number"), applicantName},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Restrict: func(context.Context) (resource.Cond, bool) { return liveParents, true },
}

// Service reads and writes entrance exam registrations.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Registration, struct{}] {
	return resource.Store[Registration, struct{}]{DB: s.DB, Spec: spec}
}

// filterConds turns a Filter into conditions; the list and the export use the same ones, so they show the same rows.
func filterConds(f Filter) []resource.Cond {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"entrance_exam_id::text", f.EntranceExamID}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	return conds
}

// ListAudited returns one page. The read is audited with the paging and filters, never the search text.
func (s Service) ListAudited(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) (crud.Page[Registration], error) {
	return s.store().ListAudited(ctx, a, map[string]any{"page": q.Page, "size": q.Size, "searched": q.Search != "",
		"entranceExamId": f.EntranceExamID, "status": f.Status}, q, filterConds(f)...)
}

// MaxExport is the most candidates one CSV export may hold; more answer TooManyError so the user narrows the filters
// instead of getting a silently cut file.
const MaxExport = 5000

// TooManyError means more candidates match than MaxExport.
type TooManyError = resource.TooManyError

// Export returns every candidate the list would show for the same search, filters and sort (paging ignored), at most
// MaxExport. The export is audited as "entrance_exam_registrations.export" with the filters and the row count, never
// the search text or a name.
func (s Service) Export(ctx context.Context, a audit.Actor, q crud.ListQuery, f Filter) ([]Registration, error) {
	return s.store().ExportAudited(ctx, a, map[string]any{"searched": q.Search != "", "entranceExamId": f.EntranceExamID, "status": f.Status},
		q, MaxExport, filterConds(f)...)
}

// CSVHeader is the export's header row.
var CSVHeader = []string{"Exam code", "Exam title", "Exam date", "Roll number", "Application number", "Applicant name", "Class", "Status"}

// WriteCSV writes the candidates as CSV (RFC 4180 quoting, header row). Cells a spreadsheet would run as a formula are
// neutralised by safeCell.
func WriteCSV(w io.Writer, items []Registration) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(CSVHeader); err != nil {
		return err
	}
	for _, x := range items {
		row := []string{x.EntranceExamCode, x.EntranceExamTitle, x.ExamDate, strconv.Itoa(x.RollNumber), x.ApplicationNumber, x.ApplicantName, x.ClassName, x.Status}
		for i := range row {
			row[i] = safeCell(row[i])
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// safeCell prefixes a cell starting with =, +, -, @, a tab or a carriage return with a single quote, so a spreadsheet
// shows it as text instead of running it as a formula (CSV injection).
func safeCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// View returns one registration; the read is audited.
func (s Service) View(ctx context.Context, a audit.Actor, id string) (Registration, error) {
	return s.store().View(ctx, a, id)
}

// Result is what Register answers: every requested applicant's registration, how many were new, how many were
// withdrawn and are registered again, and how many were registered already.
type Result struct {
	Items                           []Registration
	Created, Reregistered, Existing int
}

// closedApplications are the admission registration statuses (ADM-06) that cannot be registered for an exam (A-35 b).
var closedApplications = map[string]crud.FieldError{
	"rejected":  {Code: "application_rejected", Message: "This application was rejected and cannot be registered for an exam."},
	"withdrawn": {Code: "application_withdrawn", Message: "This application was withdrawn and cannot be registered for an exam."},
}

// Register makes applicants candidates for one exam, in one transaction: all of them or none. An applicant already
// registered is returned as is (the call can be repeated safely). A withdrawn candidate is registered again on the
// same row and keeps the roll number (A-35 c). A new or returning candidate's admission registration must not be
// rejected or withdrawn (A-35 b), must be for the exam's academic year and, when the exam is mapped to classes
// (EXM-08), for one of those classes.
func (s Service) Register(ctx context.Context, a audit.Actor, examID string, applicantIDs []string) (Result, error) {
	var fe crud.FieldErrors
	refs.Require(&fe, "entranceExamId", "an entrance exam", examID)
	// repeated ids count once; errors name the first position of an id in the request
	type pick struct {
		id string
		at int
	}
	ids, seen := []pick{}, map[string]bool{}
	for i, id := range applicantIDs {
		if id = strings.ToLower(strings.TrimSpace(id)); !seen[id] {
			seen[id] = true
			ids = append(ids, pick{id, i})
		}
	}
	switch {
	case len(ids) == 0:
		fe.Add("studentRegistrationIds", "required", "Choose at least one applicant.")
	case len(ids) > MaxBatch:
		fe.Add("studentRegistrationIds", "too_many", "Register at most 200 applicants at a time.")
	}
	if len(fe) > 0 {
		return Result{}, fe
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Result{}, tenancy.ErrNoTenant
	}
	out := Result{Items: []Registration{}}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		// the exam row lock makes concurrent registrations for one exam take turns, so the checks below stay true
		var yearID string
		var mapped bool
		err := tx.QueryRow(ctx, `SELECT year_id::text, EXISTS (SELECT 1 FROM entrance_exam_classes m WHERE m.entrance_exam_id = e.id AND m.deleted_at IS NULL)
			FROM entrance_exams e WHERE e.id::text = $1 AND e.deleted_at IS NULL FOR UPDATE`, examID).Scan(&yearID, &mapped)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.FieldErrors{{Field: "entranceExamId", Code: "not_found", Message: "This entrance exam does not exist."}}
		}
		if err != nil {
			return err
		}
		var bad crud.FieldErrors
		// writes in request order: a new row (regID empty) or a withdrawn row to register again
		type write struct{ applicantID, regID string }
		var writes []write
		for _, p := range ids {
			id, field := p.id, "studentRegistrationIds["+strconv.Itoa(p.at)+"]"
			if !refs.IsUUID(id) {
				bad.Add(field, "invalid", "This is not an applicant id.")
				continue
			}
			var appYear, appStatus string
			var inClass bool
			var existing, status *string
			err := tx.QueryRow(ctx, `SELECT g.year_id::text, g.status,
					EXISTS (SELECT 1 FROM entrance_exam_classes m WHERE m.entrance_exam_id = $2::uuid AND m.class_id = g.class_id AND m.deleted_at IS NULL),
					x.id::text, x.status
				FROM student_registrations g
				LEFT JOIN entrance_exam_registrations x ON x.student_registration_id = g.id AND x.entrance_exam_id = $2::uuid AND x.deleted_at IS NULL
				WHERE g.id = $1::uuid AND g.deleted_at IS NULL`, id, examID).Scan(&appYear, &appStatus, &inClass, &existing, &status)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				bad.Add(field, "not_found", "This applicant was not found.")
			case err != nil:
				return err
			case existing != nil && *status == StatusRegistered:
				x, err := s.store().GetIn(ctx, tx, *existing)
				if err != nil {
					return err
				}
				out.Items = append(out.Items, x)
				out.Existing++
			case closedApplications[appStatus].Code != "":
				bad.Add(field, closedApplications[appStatus].Code, closedApplications[appStatus].Message)
			case appYear != yearID:
				bad.Add(field, "other_year", "This applicant applied for another academic year than the exam's.")
			case mapped && !inClass:
				bad.Add(field, "class_not_mapped", "This applicant applied for a class the exam is not for.")
			case existing != nil:
				writes = append(writes, write{id, *existing})
			default:
				writes = append(writes, write{applicantID: id})
			}
		}
		if len(bad) > 0 {
			return bad
		}
		for _, w := range writes {
			if w.regID != "" {
				// the trigger keeps the roll number: a number is never reassigned
				if _, err := tx.Exec(ctx, `UPDATE entrance_exam_registrations SET status = 'registered', withdrawn_at = NULL, updated_by = NULLIF($2, '')::uuid
					WHERE id::text = $1`, w.regID, a.UserID); err != nil {
					return err
				}
				x, err := s.store().GetIn(ctx, tx, w.regID)
				if err != nil {
					return err
				}
				if err := audit.Record(ctx, tx, a, audit.Entry{Action: spec.Action + ".reregister", ResourceType: spec.ResourceType, ResourceID: w.regID,
					Before: map[string]any{"status": StatusWithdrawn}, After: map[string]any{"status": x.Status, "rollNumber": x.RollNumber}}); err != nil {
					return err
				}
				out.Items = append(out.Items, x)
				out.Reregistered++
				continue
			}
			id := w.applicantID
			var newID string
			if err := tx.QueryRow(ctx, `INSERT INTO entrance_exam_registrations (tenant_id, entrance_exam_id, student_registration_id, created_by, updated_by)
				VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, NULLIF($4, '')::uuid) RETURNING id::text`, t.ID, examID, id, a.UserID).Scan(&newID); err != nil {
				return err
			}
			x, err := s.store().GetIn(ctx, tx, newID)
			if err != nil {
				return err
			}
			// the trail records the links and the roll number, never the applicant's name
			if err := audit.Record(ctx, tx, a, audit.Entry{Action: spec.Action + ".create", ResourceType: spec.ResourceType, ResourceID: newID,
				After: map[string]any{"entranceExamId": examID, "studentRegistrationId": id, "rollNumber": x.RollNumber, "status": x.Status}}); err != nil {
				return err
			}
			out.Items = append(out.Items, x)
			out.Created++
		}
		return nil
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "entrance_exam_registrations_applicant_uq" {
		return Result{}, ConflictError{"already_registered", "Another change registered one of these applicants meanwhile. Try again."}
	}
	if err != nil {
		return Result{}, err
	}
	return out, nil
}

// Withdraw takes a candidate out of the exam. The roll number stays with the row and is not given to anyone else; a
// later Register for the same exam brings the candidate back with it.
func (s Service) Withdraw(ctx context.Context, a audit.Actor, id string) (Registration, error) {
	var out Registration
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM entrance_exam_registrations WHERE id::text = $1 AND deleted_at IS NULL AND `+liveParents.SQL+` FOR UPDATE`, id).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != StatusRegistered {
			return ConflictError{"withdrawn", "This candidate is already withdrawn."}
		}
		if _, err := tx.Exec(ctx, `UPDATE entrance_exam_registrations SET status = 'withdrawn', withdrawn_at = now(), updated_by = NULLIF($2, '')::uuid WHERE id::text = $1`, id, a.UserID); err != nil {
			return err
		}
		if out, err = s.store().GetIn(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: spec.Action + ".withdraw", ResourceType: spec.ResourceType, ResourceID: id,
			Before: map[string]any{"status": StatusRegistered}, After: map[string]any{"status": StatusWithdrawn}})
	})
	return out, err
}
