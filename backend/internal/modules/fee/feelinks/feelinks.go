// Package feelinks keeps the fee types a fee schedule or a late fee rule applies to, in a link table owned by it.
package feelinks

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// Max is the most fee types one owner may list.
const Max = 50

// FeeType is a linked fee type as the API shows it.
type FeeType struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// Link describes one link table: Table (fee_schedule_fee_types), OwnerCol (schedule_id) and OwnerTable (fee_schedules).
type Link struct{ Table, OwnerCol, OwnerTable string }

// Column is the SELECT expression that returns the owner's fee types as JSON, ordered by name.
func (l Link) Column() string {
	return `(SELECT COALESCE(json_agg(json_build_object('id', ft.id, 'code', ft.code, 'name', ft.name) ORDER BY ft.name, ft.id), '[]'::json)
		FROM ` + l.Table + ` x JOIN fee_types ft ON ft.tenant_id = x.tenant_id AND ft.id = x.fee_type_id
		WHERE x.tenant_id = ` + l.OwnerTable + `.tenant_id AND x.` + l.OwnerCol + ` = ` + l.OwnerTable + `.id)`
}

// Decode reads what Column returned.
func Decode(raw []byte) ([]FeeType, error) {
	out := []FeeType{}
	if len(raw) == 0 {
		return out, nil
	}
	err := json.Unmarshal(raw, &out)
	return out, err
}

// Clean trims and checks the list on its own: at least one, at most Max, no repeats.
func Clean(errs *crud.FieldErrors, ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		errs.Add("feeTypeIds", "required", "Choose at least one fee type.")
	} else if len(out) > Max {
		errs.Add("feeTypeIds", "too_many", "Choose at most 50 fee types.")
	}
	return out
}

// Check makes sure every fee type exists and is active; a type the owner already has may stay even if inactive now.
func (l Link) Check(ctx context.Context, tx pgx.Tx, ownerID string, ids []string) error {
	rows, err := tx.Query(ctx, `SELECT ft.id::text, ft.status, EXISTS (SELECT 1 FROM `+l.Table+` x WHERE x.fee_type_id = ft.id AND x.`+l.OwnerCol+`::text = $2)
		FROM fee_types ft WHERE ft.id::text = ANY($1) AND ft.deleted_at IS NULL`, ids, ownerID)
	if err != nil {
		return err
	}
	defer rows.Close()
	ok := map[string]bool{}
	for rows.Next() {
		var id, status string
		var had bool
		if err := rows.Scan(&id, &status, &had); err != nil {
			return err
		}
		ok[id] = status == "active" || had
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if !ok[id] {
			return crud.FieldErrors{{Field: "feeTypeIds", Code: "not_found", Message: "One of the fee types does not exist or is inactive."}}
		}
	}
	return nil
}

// Replace sets the owner's fee types to exactly ids.
func (l Link) Replace(ctx context.Context, tx pgx.Tx, ownerID string, ids []string) error {
	tn, ok := tenancy.FromContext(ctx)
	if !ok {
		return tenancy.ErrNoTenant
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+l.Table+` WHERE `+l.OwnerCol+`::text = $1 AND NOT (fee_type_id::text = ANY($2))`, ownerID, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+l.Table+` (tenant_id, `+l.OwnerCol+`, fee_type_id) SELECT $1::uuid, $2::uuid, unnest($3::uuid[]) ON CONFLICT DO NOTHING`, tn.ID, ownerID, ids)
	return err
}

// InUse says whether any live owner in any link table still lists the fee type.
func InUse(ctx context.Context, tx pgx.Tx, feeTypeID string) (bool, error) {
	var used bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fee_schedule_fee_types x JOIN fee_schedules o ON o.tenant_id = x.tenant_id AND o.id = x.schedule_id AND o.deleted_at IS NULL WHERE x.fee_type_id::text = $1)
		OR EXISTS (SELECT 1 FROM late_fee_rule_fee_types x JOIN late_fee_rules o ON o.tenant_id = x.tenant_id AND o.id = x.rule_id AND o.deleted_at IS NULL WHERE x.fee_type_id::text = $1)
		OR EXISTS (SELECT 1 FROM fee_structures x WHERE x.fee_type_id::text = $1)
		OR EXISTS (SELECT 1 FROM student_concession_fee_types x JOIN student_concessions o ON o.tenant_id = x.tenant_id AND o.id = x.concession_id AND o.deleted_at IS NULL WHERE x.fee_type_id::text = $1)`, feeTypeID).Scan(&used)
	return used, err
}
