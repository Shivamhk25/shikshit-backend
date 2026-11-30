package transportvehicles

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// KindDocumentExpiry is the notification kind of a vehicle document reminder.
const KindDocumentExpiry = "trn.vehicle_document_expiry"

// documentNames are how the reminders name each document: at the start of a title, and inside a sentence.
var documentNames = map[string][2]string{
	"fitness": {"Fitness certificate", "fitness certificate"}, "permit": {"Permit", "permit"},
	"insurance": {"Insurance", "insurance"}, "puc": {"PUC certificate", "PUC certificate"},
}

// dueSQL inserts the reminder each vehicle document is due today ($1, India date) and returns the ones not sent
// before. The stage follows the days left: 8 to 30 days is the 30-day reminder, 1 to 7 the 7-day one, 0 the one on
// the day; a day missed (the server was down) is not sent late, the next stage is. Vehicles out of use are skipped.
const dueSQL = `WITH due AS (
	SELECT v.tenant_id, v.id, d.doc, d.expires_on, d.expires_on - $1::date AS days_left
	FROM transport_vehicles v
	CROSS JOIN LATERAL (VALUES ('fitness', v.fitness_expires_on), ('permit', v.permit_expires_on),
		('insurance', v.insurance_expires_on), ('puc', v.puc_expires_on)) AS d(doc, expires_on)
	WHERE v.deleted_at IS NULL AND v.status <> 'inactive' AND d.expires_on BETWEEN $1::date AND $1::date + 30
), sent AS (
	INSERT INTO transport_vehicle_reminders (tenant_id, vehicle_id, document, expires_on, stage)
	SELECT tenant_id, id, doc, expires_on, CASE WHEN days_left = 0 THEN 'on_the_day' WHEN days_left <= 7 THEN '7_days' ELSE '30_days' END
	FROM due
	ON CONFLICT DO NOTHING
	RETURNING vehicle_id, document, expires_on
)
SELECT v.code, v.registration_number, s.document, s.expires_on::text, s.expires_on - $1::date
FROM sent s JOIN transport_vehicles v ON v.id = s.vehicle_id
ORDER BY v.code, s.document`

// recipientsSQL finds who hears about the institute's vehicle documents today: its active users who hold a Transport
// manager role, or, when it has none, its active Principals (A-42 a). Reminders sent to a Principal are recorded like
// any other, so a Transport manager added later gets only the stages not yet sent.
const recipientsSQL = `WITH holders AS (
	SELECT DISTINCT u.id::text AS id, r.template_code FROM users u
	JOIN user_roles ur ON ur.tenant_id = u.tenant_id AND ur.user_id = u.id AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now())
	JOIN roles r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL AND r.template_code IN ('transport_manager', 'principal')
	WHERE u.status = 'active' AND u.deleted_at IS NULL
)
SELECT DISTINCT id FROM holders
WHERE template_code = 'transport_manager'
	OR NOT EXISTS (SELECT 1 FROM holders WHERE template_code = 'transport_manager')
ORDER BY id`

// SendExpiryReminders reminds the Transport managers of every institute with the transport module about vehicle
// documents that expire in 30 days, in 7 days or today (India time, from now), once each. An institute without an
// active Transport manager reminds its active Principals instead (A-42 a); one with neither gets none and nothing is
// marked sent, so someone added later still gets the current stage. It returns how many reminders were sent. It runs
// from the hourly maintenance pass and is safe to run often or on several servers at once: a reminder is recorded and
// announced in one transaction, and recorded once.
func SendExpiryReminders(ctx context.Context, db tenancy.Beginner, now time.Time) (int, error) {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		return 0, err
	}
	today := now.In(loc).Format("2006-01-02")
	var tenants []string
	err = tenancy.WithTx(ctx, db, "", tenancy.TierPlatform, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id::text FROM tenants t
			JOIN tenant_modules m ON m.tenant_id = t.id AND m.module_code = 'trn' AND m.enabled
			WHERE t.deleted_at IS NULL ORDER BY t.id`)
		if err != nil {
			return err
		}
		tenants, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return 0, err
	}
	sent, errs := 0, []error{}
	for _, id := range tenants {
		n, err := remindInstitute(tenancy.WithTenant(ctx, tenancy.Tenant{ID: id}), db, id, today)
		if err != nil {
			errs = append(errs, fmt.Errorf("institute %s: %w", id, err))
			continue
		}
		sent += n
	}
	return sent, errors.Join(errs...)
}

func remindInstitute(ctx context.Context, db tenancy.Beginner, tenantID, today string) (int, error) {
	sent := 0
	err := tenancy.WithTx(ctx, db, tenantID, tenancy.TierTenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, recipientsSQL)
		if err != nil {
			return err
		}
		who, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(who) == 0 {
			return err
		}
		type due struct {
			code, plate, doc, on string
			left                 int
		}
		rows, err = tx.Query(ctx, dueSQL, today)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
			var d due
			return d, r.Scan(&d.code, &d.plate, &d.doc, &d.on, &d.left)
		})
		if err != nil {
			return err
		}
		for _, d := range list {
			when := fmt.Sprintf("expires in %d days", d.left)
			switch d.left {
			case 0:
				when = "expires today"
			case 1:
				when = "expires tomorrow"
			}
			on, _ := time.Parse("2006-01-02", d.on)
			n := notify.Notification{Kind: KindDocumentExpiry, Title: truncate(documentNames[d.doc][0]+" of "+d.code+" "+when, notify.MaxTitle),
				Body: truncate(fmt.Sprintf("%s (%s): the %s is valid until %s. Renew it and update the vehicle's date.",
					d.code, d.plate, documentNames[d.doc][1], on.Format("2 Jan 2006")), notify.MaxBody),
				Link: "/transport-vehicles"}
			if err := notify.Notify(ctx, tx, who, n); err != nil {
				return err
			}
			sent++
		}
		return nil
	})
	return sent, err
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
