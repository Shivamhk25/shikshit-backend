package migrations_test

import (
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/shared/dbtest"
	"github.com/Shivamhk25/shikshit-backend/backend/migrations"
)

// TestDevicesMigrationDownThenUp (000135): the down file removes the tables, the type and the grants, and the up file
// runs again on top of that.
func TestDevicesMigrationDownThenUp(t *testing.T) {
	conn := dbtest.New(t).Admin(t)
	run := func(name string) {
		t.Helper()
		b, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(bg, string(b)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	count := func(sql string) int { t.Helper(); return mustScan[int](t, conn.QueryRow(bg, sql)) }
	tables := `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('devices', 'device_credentials')`
	grants := `SELECT count(*) FROM permissions WHERE code LIKE 'dev.devices\_%'`
	if count(tables) != 2 || count(grants) == 0 {
		t.Fatal("the devices migration has not been applied")
	}
	run("000135_devices.down.sql")
	if count(tables) != 0 || count(grants) != 0 || count(`SELECT count(*) FROM pg_type WHERE typname = 'device_class'`) != 0 {
		t.Error("the down migration left tables, the type or permissions behind")
	}
	run("000135_devices.down.sql") // safe to repeat
	run("000135_devices.up.sql")
	if count(tables) != 2 || count(grants) == 0 {
		t.Error("the up migration did not restore the tables and permissions")
	}
}
