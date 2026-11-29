// Package feestructures implements FEE-11 Fee Structures: the amount of each fee type for one class in one academic
// year, read and saved as a whole class at a time. Amounts are paise (INR).
package feestructures

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/yearcheck"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrNotFound is returned when the class does not exist.
var ErrNotFound = resource.ErrNotFound

// MaxPaise is the largest amount accepted (₹1 crore).
const MaxPaise = 1_000_000_000

// Row is one fee type for the class: its amount, or none when not set up.
type Row struct {
	FeeTypeID, FeeTypeCode, FeeTypeName, CategoryName, Frequency, Status string
	Amount                                                               *int
}

// Matrix is every fee type for one class in one year.
type Matrix struct {
	YearID, YearName, ClassID, ClassName string
	Rows                                 []Row
	// Total is the sum of the amounts set, in paise (each counted once, whatever its frequency).
	Total int
}

// Item is one amount in a save; a nil Amount removes it.
type Item struct {
	FeeTypeID string
	Amount    *int
}

// Result says what a save did.
type Result struct{ Created, Updated, Removed, Unchanged int }

// Service reads and saves fee structures.
type Service struct{ DB tenancy.Beginner }

func classOf(ctx context.Context, tx pgx.Tx, yearID, classID string) (string, string, error) {
	if _, _, err := yearcheck.Dates(ctx, tx, yearID); err != nil {
		return "", "", err
	}
	var year, class string
	err := tx.QueryRow(ctx, `SELECT (SELECT name FROM academic_years WHERE id::text = $1), name FROM classes WHERE id::text = $2 AND deleted_at IS NULL`, yearID, classID).Scan(&year, &class)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return year, class, err
}

// Get returns the class's matrix: every live fee type (active ones, and inactive ones that still have an amount).
func (s Service) Get(ctx context.Context, yearID, classID string) (Matrix, error) {
	out := Matrix{YearID: yearID, ClassID: classID, Rows: []Row{}}
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out.YearName, out.ClassName, err = classOf(ctx, tx, yearID, classID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT ft.id::text, ft.code, ft.name, c.name, ft.frequency, ft.status, fs.amount
			FROM fee_types ft
			JOIN fee_categories c ON c.tenant_id = ft.tenant_id AND c.id = ft.category_id
			LEFT JOIN fee_structures fs ON fs.tenant_id = ft.tenant_id AND fs.fee_type_id = ft.id AND fs.year_id::text = $1 AND fs.class_id::text = $2
			WHERE ft.deleted_at IS NULL AND (ft.status = 'active' OR fs.id IS NOT NULL)
			ORDER BY c.name, ft.name, ft.id`, yearID, classID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Row
			if err := rows.Scan(&r.FeeTypeID, &r.FeeTypeCode, &r.FeeTypeName, &r.CategoryName, &r.Frequency, &r.Status, &r.Amount); err != nil {
				return err
			}
			if r.Amount != nil {
				out.Total += *r.Amount
			}
			out.Rows = append(out.Rows, r)
		}
		return rows.Err()
	})
	return out, err
}

// Save sets the amounts of one class for one year, all or nothing. Fee types not listed keep their amount.
func (s Service) Save(ctx context.Context, a audit.Actor, yearID, classID string, items []Item) (Result, error) {
	var fe crud.FieldErrors
	if len(items) == 0 || len(items) > 200 {
		fe.Add("items", "invalid_count", "Send between 1 and 200 amounts.")
	}
	seen := map[string]bool{}
	for i := range items {
		it := &items[i]
		it.FeeTypeID = strings.TrimSpace(it.FeeTypeID)
		key := "items[" + it.FeeTypeID + "].amount"
		if seen[it.FeeTypeID] {
			fe.Add("items["+it.FeeTypeID+"].feeTypeId", "duplicate", "This fee type is listed twice.")
		}
		seen[it.FeeTypeID] = true
		if it.Amount != nil && (*it.Amount <= 0 || *it.Amount > MaxPaise) {
			fe.Add(key, "out_of_range", "Enter an amount above zero, or leave it empty to remove it.")
		}
	}
	if err := fe.OrNil(); err != nil {
		return Result{}, err
	}
	var out Result
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, _, err := classOf(ctx, tx, yearID, classID); err != nil {
			return err
		}
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.FeeTypeID
		}
		status := map[string]string{}
		current := map[string]int{}
		rows, err := tx.Query(ctx, `SELECT ft.id::text, ft.status, fs.amount FROM fee_types ft
			LEFT JOIN fee_structures fs ON fs.tenant_id = ft.tenant_id AND fs.fee_type_id = ft.id AND fs.year_id::text = $2 AND fs.class_id::text = $3
			WHERE ft.id::text = ANY($1) AND ft.deleted_at IS NULL FOR UPDATE OF ft`, ids, yearID, classID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, st string
			var amt *int
			if err := rows.Scan(&id, &st, &amt); err != nil {
				return err
			}
			status[id] = st
			if amt != nil {
				current[id] = *amt
			}
		}
		rows.Close()
		var fe crud.FieldErrors
		for _, it := range items {
			_, had := current[it.FeeTypeID]
			switch {
			case status[it.FeeTypeID] == "":
				fe.Add("items["+it.FeeTypeID+"].feeTypeId", "not_found", "This fee type does not exist.")
			case status[it.FeeTypeID] != "active" && it.Amount != nil && !had:
				fe.Add("items["+it.FeeTypeID+"].feeTypeId", "inactive", "This fee type is inactive; it cannot be added to a class.")
			}
		}
		if err := fe.OrNil(); err != nil {
			return err
		}
		tn, ok := tenancy.FromContext(ctx)
		if !ok {
			return tenancy.ErrNoTenant
		}
		changes := []map[string]any{}
		for _, it := range items {
			old, had := current[it.FeeTypeID]
			switch {
			case it.Amount == nil && !had, it.Amount != nil && had && old == *it.Amount:
				out.Unchanged++
				continue
			case it.Amount == nil:
				if _, err := tx.Exec(ctx, `DELETE FROM fee_structures WHERE year_id::text = $1 AND class_id::text = $2 AND fee_type_id::text = $3`, yearID, classID, it.FeeTypeID); err != nil {
					return err
				}
				out.Removed++
			default:
				if _, err := tx.Exec(ctx, `INSERT INTO fee_structures (tenant_id, year_id, class_id, fee_type_id, amount, created_by, updated_by)
					VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6::uuid, $6::uuid)
					ON CONFLICT (tenant_id, year_id, class_id, fee_type_id) DO UPDATE SET amount = EXCLUDED.amount, updated_by = EXCLUDED.updated_by`,
					tn.ID, yearID, classID, it.FeeTypeID, *it.Amount, a.UserID); err != nil {
					return err
				}
				if had {
					out.Updated++
				} else {
					out.Created++
				}
			}
			ch := map[string]any{"feeTypeId": it.FeeTypeID, "after": it.Amount}
			if had {
				ch["before"] = old
			}
			changes = append(changes, ch)
		}
		if len(changes) == 0 {
			return nil
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "fee_structures.save", ResourceType: "fee_structure", ResourceID: classID,
			After: map[string]any{"yearId": yearID, "classId": classID, "changes": changes}})
	})
	return out, err
}
