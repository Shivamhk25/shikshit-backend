// Package dutyrosters implements ACA-09 Duty Rosters: a standing plan for one duty type ("gate duty every Monday from
// 1 June"). A roster records how the duty repeats and between which dates. It does not create duty assignments
// (ACA-19): how a roster becomes assignments (who, on which days, closed days, short months) is not decided yet.
package dutyrosters

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutytypes"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/colleagues"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the roster does not exist in this institute.
var ErrNotFound = resource.ErrNotFound

// Repeats are how a roster repeats; Weekdays the days a weekly roster may fall on.
var (
	Repeats  = []string{"daily", "weekly", "monthly"}
	Weekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}
)

// Roster is a duty roster as the API shows it.
type Roster struct {
	ID                string    `json:"id"`
	Code              string    `json:"code"`
	Title             string    `json:"title"`
	DutyTypeID        string    `json:"dutyTypeId"`
	DutyTypeName      string    `json:"dutyTypeName"`
	Repeats           string    `json:"repeats"`
	Weekday           *string   `json:"weekday"`
	DayOfMonth        *int      `json:"dayOfMonth"`
	FromDate          string    `json:"fromDate"`
	UntilDate         *string   `json:"untilDate"`
	StartTime         *string   `json:"startTime"`
	EndTime           *string   `json:"endTime"`
	IncludeClosedDays bool      `json:"includeClosedDays"`
	Notes             *string   `json:"notes"`
	Status            string    `json:"status"`
	Staff             []Member  `json:"staff"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

// Member is one person in a roster's rotation; Position 1 is first.
type Member struct {
	UserID   string `json:"userId"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

// MaxStaff is the most people a roster can rotate through.
const MaxStaff = 50

// Input is what create and replace accept. Weekday is "" when not given. StaffUserIds is the rotation, in order.
type Input struct {
	Code, Title, DutyTypeID, Repeats, Weekday string
	DayOfMonth                                *int
	FromDate                                  string
	UntilDate, StartTime, EndTime             *string
	IncludeClosedDays                         bool
	Notes                                     *string
	Status                                    string
	StaffUserIds                              []string
}

// Filter narrows a list.
type Filter struct{ DutyTypeID, Repeats, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"code": "lower(code)", "title": "title", "dutyTypeName": "duty_type_name", "repeats": "repeats", "fromDate": "from_date", "createdAt": "created_at"}

// DefaultSort lists by code.
const DefaultSort = "code"

const columns = `id::text, code, title, duty_type_id::text,
	(SELECT t.name FROM duty_types t WHERE t.tenant_id = duty_rosters.tenant_id AND t.id = duty_rosters.duty_type_id) AS duty_type_name,
	repeats, weekday, day_of_month, from_date::text, until_date::text, start_time, end_time, include_closed_days, notes, status, created_at, updated_at`

func scan(r resource.Scanner) (Roster, error) {
	var d Roster
	err := r.Scan(&d.ID, &d.Code, &d.Title, &d.DutyTypeID, &d.DutyTypeName, &d.Repeats, &d.Weekday, &d.DayOfMonth, &d.FromDate, &d.UntilDate,
		&d.StartTime, &d.EndTime, &d.IncludeClosedDays, &d.Notes, &d.Status, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

// Normalise trims, defaults and validates. A weekday is needed exactly for a weekly roster and a day of the month for a
// monthly one; the one that does not apply is cleared, so a client that switches the pattern leaves nothing stale.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.Code, in.Title, in.DutyTypeID = strings.TrimSpace(in.Code), strings.TrimSpace(in.Title), strings.TrimSpace(in.DutyTypeID)
	in.Repeats, in.Weekday, in.FromDate = strings.TrimSpace(in.Repeats), strings.TrimSpace(in.Weekday), strings.TrimSpace(in.FromDate)
	in.UntilDate, in.StartTime, in.EndTime, in.Notes = crud.TrimPtr(in.UntilDate), crud.TrimPtr(in.StartTime), crud.TrimPtr(in.EndTime), crud.TrimPtr(in.Notes)
	if in.Status == "" {
		in.Status = "active"
	}
	errs.Required("code", "a code", in.Code, 20)
	errs.Required("title", "a title", in.Title, 100)
	if in.DutyTypeID == "" {
		errs.Add("dutyTypeId", "required", "Choose a duty type.")
	}
	errs.Choice("repeats", in.Repeats, Repeats...)
	if in.Repeats != "weekly" {
		in.Weekday = ""
	} else if in.Weekday == "" {
		errs.Add("weekday", "required", "Choose the weekday a weekly roster falls on.")
	} else {
		errs.Choice("weekday", in.Weekday, Weekdays...)
	}
	if in.Repeats != "monthly" {
		in.DayOfMonth = nil
	} else if in.DayOfMonth == nil {
		errs.Add("dayOfMonth", "required", "Enter the day of the month a monthly roster falls on.")
	} else {
		errs.Range("dayOfMonth", "day of month", *in.DayOfMonth, 1, 31)
	}
	if in.UntilDate != nil {
		errs.DateRange("fromDate", "untilDate", in.FromDate, *in.UntilDate)
	} else if _, err := time.Parse(crud.DateLayout, in.FromDate); err != nil {
		errs.Add("fromDate", "invalid_date", "Enter a valid date.")
	}
	dutytypes.CheckTimes(&errs, in.StartTime, in.EndTime)
	errs.Optional("notes", "notes", in.Notes, 1000)
	errs.Choice("status", in.Status, "active", "inactive")
	staff := make([]string, len(in.StaffUserIds))
	for i, id := range in.StaffUserIds {
		staff[i] = strings.TrimSpace(id)
	}
	in.StaffUserIds = staff
	checkStaffList(&errs, in.StaffUserIds, in.Status)
	return in, errs.OrNil()
}

// checkStaffList validates the shape of the rotation: 1 to 50 different people, and at least one while the roster is
// active. Whether they are active staff of a fitting type is checked against the database in Check.
func checkStaffList(errs *crud.FieldErrors, ids []string, status string) {
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			errs.Add("staffUserIds", "duplicate", "Each person can be on a roster once.")
			break
		}
		seen[id] = true
	}
	switch {
	case len(ids) > MaxStaff:
		errs.Add("staffUserIds", "too_many", "A roster can have at most 50 people.")
	case len(ids) == 0 && status == "active":
		errs.Add("staffUserIds", "required", "Choose the staff who take turns on this duty.")
	}
}

// weekdayArg is the value stored for the weekday: NULL unless weekly.
func weekdayArg(w string) *string {
	if w == "" {
		return nil
	}
	return &w
}

// spec builds the resource definition; now is the clock the generation uses for "today".
func spec(now func() time.Time) resource.Spec[Roster, Input] {
	return resource.Spec[Roster, Input]{
		Table: "duty_rosters", Action: "duty_rosters", ResourceType: "duty_roster",
		Columns: columns, Scan: scan, ID: func(d Roster) string { return d.ID },
		WriteColumns: []string{"code", "title", "duty_type_id", "repeats", "weekday", "day_of_month", "from_date", "until_date", "start_time", "end_time", "include_closed_days", "notes", "status"},
		Args: func(in Input) []any {
			return []any{in.Code, in.Title, in.DutyTypeID, in.Repeats, weekdayArg(in.Weekday), in.DayOfMonth, in.FromDate, in.UntilDate, in.StartTime, in.EndTime, in.IncludeClosedDays, in.Notes, in.Status}
		},
		SearchColumns: []string{"code", "title"},
		Sorts:         SortKeys, DefaultSort: DefaultSort,
		Normalise: Normalise,
		// the duty type must exist and be active, unless the roster already has it; every person on the list must be an
		// active staff member whose staff type fits the duty type (the same rule as a duty assignment's person)
		Check: func(ctx context.Context, tx pgx.Tx, id string, in Input) error {
			var fe crud.FieldErrors
			keep := false
			if id != "" {
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM duty_rosters WHERE id::text = $1 AND duty_type_id::text = $2)`, id, in.DutyTypeID).Scan(&keep); err != nil {
					return err
				}
			}
			if err := dutytypes.Usable(ctx, tx, &fe, "dutyTypeId", in.DutyTypeID, keep); err != nil {
				return err
			}
			for _, who := range in.StaffUserIds {
				ok, err := colleagues.Is(ctx, tx, who)
				if err != nil {
					return err
				}
				if !ok {
					fe.Add("staffUserIds", "not_found", "Everyone on the roster must be an active staff member of this institute.")
					break
				}
			}
			if len(fe) == 0 {
				for _, who := range in.StaffUserIds {
					if err := dutytypes.StaffMatches(ctx, tx, &fe, "staffUserIds", in.DutyTypeID, who); err != nil {
						return err
					}
				}
			}
			return fe.OrNil()
		},
		// the rotation is saved with the roster, and the roster's future assignments are replaced in the same transaction
		AfterWrite: func(ctx context.Context, tx pgx.Tx, actor audit.Actor, id string, in Input) error {
			if _, err := tx.Exec(ctx, `DELETE FROM duty_roster_staff WHERE roster_id = $1::uuid`, id); err != nil {
				return err
			}
			if len(in.StaffUserIds) > 0 {
				pos := make([]int, len(in.StaffUserIds))
				for i := range pos {
					pos[i] = i + 1
				}
				if _, err := tx.Exec(ctx, `INSERT INTO duty_roster_staff (tenant_id, roster_id, position, staff_user_id)
					SELECT app_current_tenant(), $1::uuid, x.p, x.u FROM unnest($2::int[], $3::uuid[]) AS x(p, u)`, id, pos, in.StaffUserIds); err != nil {
					return err
				}
			}
			_, err := generate(ctx, tx, actor, id, now(), true, true)
			return err
		},
		Constraints: map[string]crud.FieldError{
			"duty_rosters_tenant_code_uq":              {Field: "code", Code: "duplicate", Message: "Another duty roster already uses this code."},
			"duty_rosters_tenant_id_duty_type_id_fkey": {Field: "dutyTypeId", Code: "not_found", Message: "This duty type does not exist."},
		},
	}
}

// Service reads and writes duty rosters. Now is the clock (time.Now when nil), for tests.
type Service struct {
	DB  tenancy.Beginner
	Now func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s Service) store() resource.Store[Roster, Input] {
	return resource.Store[Roster, Input]{DB: s.DB, Spec: spec(s.now)}
}

// withStaff fills in the rotation of each roster, in one query.
func (s Service) withStaff(ctx context.Context, items []Roster) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]string, len(items))
	at := map[string]int{}
	for i := range items {
		ids[i], at[items[i].ID] = items[i].ID, i
		items[i].Staff = []Member{}
	}
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT rs.roster_id::text, rs.staff_user_id::text, u.display_name, rs.position
			FROM duty_roster_staff rs JOIN users u ON u.tenant_id = rs.tenant_id AND u.id = rs.staff_user_id
			WHERE rs.roster_id = ANY($1::uuid[]) ORDER BY rs.roster_id, rs.position`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var rid string
			var m Member
			if err := rows.Scan(&rid, &m.UserID, &m.Name, &m.Position); err != nil {
				return err
			}
			items[at[rid]].Staff = append(items[at[rid]].Staff, m)
		}
		return rows.Err()
	})
}

// List returns one page of rosters.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter) (crud.Page[Roster], error) {
	var conds []resource.Cond
	for _, c := range []struct{ col, v string }{{"duty_type_id::text", f.DutyTypeID}, {"repeats", f.Repeats}, {"status", f.Status}} {
		if c.v != "" {
			conds = append(conds, resource.Cond{SQL: c.col + " = ?", Args: []any{c.v}})
		}
	}
	p, err := s.store().List(ctx, q, conds...)
	if err != nil {
		return p, err
	}
	return p, s.withStaff(ctx, p.Items)
}

// one fills the rotation of a single roster after a read or write.
func (s Service) one(ctx context.Context, r Roster, err error) (Roster, error) {
	if err != nil {
		return r, err
	}
	items := []Roster{r}
	if err := s.withStaff(ctx, items); err != nil {
		return Roster{}, err
	}
	return items[0], nil
}

// Get returns one roster.
func (s Service) Get(ctx context.Context, id string) (Roster, error) {
	r, err := s.store().Get(ctx, id)
	return s.one(ctx, r, err)
}

// Create adds a roster and creates its assignments for the next 30 days.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input) (Roster, error) {
	r, err := s.store().Create(ctx, a, in)
	return s.one(ctx, r, err)
}

// Update replaces a roster's fields and its rotation, and regenerates its future assignments.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, in Input) (Roster, error) {
	r, err := s.store().Update(ctx, a, id, in)
	return s.one(ctx, r, err)
}

// Delete soft-deletes a roster and removes its future generated assignments in the same transaction.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.store().DeleteIn(ctx, tx, a, id); err != nil {
			return err
		}
		return removeAll(ctx, tx, a, id, s.now())
	})
}
