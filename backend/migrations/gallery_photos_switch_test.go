package migrations_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
)

// Migration 000152: the school's photo switch is off unless set, the application role can change only its own
// institute's switch through the narrow function, and a session with no institute cannot call it.
func TestGalleryPhotosSwitchIsPerInstituteAndOffByDefault(t *testing.T) {
	d := dbtest.New(t)
	admin0, app := d.Admin(t), d.App(t)
	defer admin0.Close(bg)
	defer app.Close(bg)
	alpha, bravo := newTenant(t, admin0, "alpha"), newTenant(t, admin0, "bravo")
	on := func(tenant string) bool {
		return mustScan[bool](t, admin0.QueryRow(bg, `SELECT COALESCE((settings->>'galleryPhotosEnabled')::boolean, false) FROM tenants WHERE id = $1`, tenant))
	}
	if on(alpha) || on(bravo) {
		t.Fatal("photos must be off by default")
	}
	commitCtx(t, app, alpha, "user", func(tx pgx.Tx) {
		if _, err := tx.Exec(bg, `SELECT set_gallery_photos_enabled(true)`); err != nil {
			t.Fatal(err)
		}
	})
	if !on(alpha) || on(bravo) {
		t.Errorf("alpha on = %v, bravo on = %v; only alpha must be on", on(alpha), on(bravo))
	}
	expectCode(t, app, "", "user", "42501", `SELECT set_gallery_photos_enabled(true)`)
	expectCode(t, app, alpha, "user", "23514", `SELECT set_gallery_photos_enabled(NULL)`)
	// an institute cannot write its own tenants row directly: the change is refused or touches nothing
	inCtx(t, app, alpha, "user", func(tx pgx.Tx) {
		_, _ = tx.Exec(bg, `UPDATE tenants SET settings = '{"galleryPhotosEnabled": false}' WHERE id = $1`, alpha)
	})
	if !on(alpha) {
		t.Error("an institute switched its own setting off by writing to tenants")
	}
}
