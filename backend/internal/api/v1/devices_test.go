package apiv1_test

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/dev/devices"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

type deviceOut struct {
	ID          string  `json:"id"`
	DeviceClass string  `json:"deviceClass"`
	Serial      string  `json:"serial"`
	Status      string  `json:"status"`
	Health      string  `json:"health"`
	KeyPrefix   *string `json:"keyPrefix"`
}

type deviceKeyOut struct {
	Device deviceOut `json:"device"`
	APIKey string    `json:"apiKey"`
}

type devicePageOut struct {
	Items []deviceOut `json:"items"`
	Page  struct{ Total int }
}

// newDeviceStack is the users stack with the devices module on for both institutes.
func newDeviceStack(t *testing.T) usersStack {
	t.Helper()
	s := newUsersStack(t)
	for _, id := range s.tenant {
		if _, err := s.adm.Exec(bg, `INSERT INTO tenant_modules (tenant_id, module_code) VALUES ($1, 'dev') ON CONFLICT DO NOTHING`, id); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func deviceBody(class, serial string) string {
	return `{"deviceClass":"` + class + `","vendor":"Acme","model":"X1","serial":"` + serial + `","name":"Unit ` + serial + `"}`
}

func (s usersStack) newDevice(t *testing.T, host, tok, class, serial string) deviceKeyOut {
	t.Helper()
	rec := s.do(http.MethodPost, host, "/devices", tok, deviceBody(class, serial))
	want(t, rec, http.StatusCreated, "")
	return decode[deviceKeyOut](t, rec)
}

func (s usersStack) deviceKeyActive(t *testing.T, tenant, key string) bool {
	t.Helper()
	ctx := tenancy.WithTenant(bg, tenancy.Tenant{ID: s.tenant[tenant], Code: tenant, Name: tenant, Status: "live"})
	_, ok, err := devices.Service{DB: s.app}.KeyActive(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestDeviceRegistrationShowsTheKeyOnceAndStoresOnlyItsHash(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)

	made := s.newDevice(t, alphaHost, admin, "gps_tracker", "SN-1")
	if !strings.HasPrefix(made.APIKey, "shd_") || len(made.APIKey) != 4+64 || made.Device.Health != "never_seen" || made.Device.Status != "enabled" {
		t.Fatalf("created = %+v", made)
	}
	if made.Device.KeyPrefix == nil || *made.Device.KeyPrefix != made.APIKey[:12] {
		t.Errorf("prefix = %v", made.Device.KeyPrefix)
	}
	// the database holds the SHA-256 of the key and nothing else of it
	var stored []byte
	var prefix string
	if err := s.adm.QueryRow(bg, `SELECT key_hash, key_prefix FROM device_credentials WHERE device_id = $1::uuid`, made.Device.ID).Scan(&stored, &prefix); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(made.APIKey))
	if string(stored) != string(sum[:]) || prefix != made.APIKey[:12] {
		t.Errorf("stored hash or prefix wrong")
	}
	// later reads never return the key
	for _, path := range []string{"/devices/" + made.Device.ID, "/devices"} {
		if body := s.do(http.MethodGet, alphaHost, path, admin, "").Body.String(); strings.Contains(body, made.APIKey) || strings.Contains(body, "apiKey") {
			t.Errorf("GET %s returned key material: %s", path, body)
		}
	}
	// the audit trail names the device and never holds the key
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'devices.create' AND resource_id = $1`, made.Device.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("devices.create audit rows = %d (%v)", n, err)
	}
	if !s.deviceKeyActive(t, "alpha", made.APIKey) {
		t.Error("the new key does not work")
	}
	if s.deviceKeyActive(t, "beta", made.APIKey) {
		t.Error("alpha's key works in beta")
	}
}

func TestDeviceKeyRotationRevokesTheOldKeyAtOnceAndAuditsWithoutKeys(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	made := s.newDevice(t, alphaHost, admin, "card_reader", "R-1")

	rec := s.do(http.MethodPost, alphaHost, "/devices/"+made.Device.ID+"/rotate-key", admin, "")
	want(t, rec, http.StatusOK, "")
	rotated := decode[deviceKeyOut](t, rec)
	if rotated.APIKey == made.APIKey || !strings.HasPrefix(rotated.APIKey, "shd_") {
		t.Fatalf("rotated key = %q", rotated.APIKey)
	}
	if s.deviceKeyActive(t, "alpha", made.APIKey) {
		t.Error("the old key still works after rotation")
	}
	if !s.deviceKeyActive(t, "alpha", rotated.APIKey) {
		t.Error("the new key does not work")
	}
	var active, total int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FILTER (WHERE revoked_at IS NULL), count(*) FROM device_credentials WHERE device_id = $1::uuid`, made.Device.ID).Scan(&active, &total); err != nil || active != 1 || total != 2 {
		t.Errorf("credentials active=%d total=%d (%v)", active, total, err)
	}
	if rotated.Device.KeyPrefix == nil || *rotated.Device.KeyPrefix != rotated.APIKey[:12] {
		t.Errorf("prefix after rotation = %v", rotated.Device.KeyPrefix)
	}
	// no audit row, anywhere, holds either key or its hash
	var rows int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE action = 'devices.rotate_key' AND resource_id = $1`, made.Device.ID).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("devices.rotate_key audit rows = %d (%v)", rows, err)
	}
	var leaked int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM audit_log WHERE strpos(audit_log::text, $1) > 0 OR strpos(audit_log::text, $2) > 0 OR strpos(audit_log::text, 'shd_') > 0 OR strpos(audit_log::text, encode(sha256($1::bytea), 'hex')) > 0`, made.APIKey, rotated.APIKey).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("audit rows with key material = %d (%v)", leaked, err)
	}
	// disabling or deleting the device stops its key too
	want(t, s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"status":"disabled"}`), http.StatusOK, "")
	if s.deviceKeyActive(t, "alpha", rotated.APIKey) {
		t.Error("a disabled device's key works")
	}
	want(t, s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"status":"enabled"}`), http.StatusOK, "")
	want(t, s.do(http.MethodDelete, alphaHost, "/devices/"+made.Device.ID, admin, ""), http.StatusNoContent, "")
	if s.deviceKeyActive(t, "alpha", rotated.APIKey) {
		t.Error("a deleted device's key works")
	}
	want(t, s.do(http.MethodGet, alphaHost, "/devices/"+made.Device.ID, admin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPost, alphaHost, "/devices/"+made.Device.ID+"/rotate-key", admin, ""), http.StatusNotFound, "not_found")
}

func TestDeviceOneInstituteCannotSeeOrChangeAnothers(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	betaAdmin := s.signIn(t, betaHost, "betaadmin", password)
	a := s.newDevice(t, alphaHost, admin, "locker_controller", "SAME-1")
	// the same serial in another institute is a different device
	b := s.newDevice(t, betaHost, betaAdmin, "locker_controller", "SAME-1")

	path := "/devices/" + a.Device.ID
	want(t, s.do(http.MethodGet, betaHost, path, betaAdmin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPatch, betaHost, path, betaAdmin, `{"name":"hijack"}`), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPost, betaHost, path+"/rotate-key", betaAdmin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodDelete, betaHost, path, betaAdmin, ""), http.StatusNotFound, "not_found")
	if got := decode[devicePageOut](t, s.do(http.MethodGet, betaHost, "/devices", betaAdmin, "")); got.Page.Total != 1 || got.Items[0].ID != b.Device.ID {
		t.Errorf("beta list = %+v", got)
	}
	// alpha's device is untouched and its key still works
	if !s.deviceKeyActive(t, "alpha", a.APIKey) {
		t.Error("alpha's key stopped working")
	}
	var name string
	if err := s.adm.QueryRow(bg, `SELECT name FROM devices WHERE id = $1::uuid`, a.Device.ID).Scan(&name); err != nil || name == "hijack" {
		t.Errorf("name = %q (%v)", name, err)
	}
	// the runtime role sees only its own institute's rows, including credentials
	ctx := tenancy.WithTenant(bg, tenancy.Tenant{ID: s.tenant["beta"], Code: "beta", Name: "beta", Status: "live"})
	if err := tenancy.WithTenantTx(ctx, s.app, func(ctx2 context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx2, `SELECT count(*) FROM device_credentials WHERE device_id = $1::uuid`, a.Device.ID).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("beta reads %d of alpha's credentials", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceClassPermissionsFilterAndGateEveryOperation(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	gps := s.newDevice(t, alphaHost, admin, "gps_tracker", "G-1")
	locker := s.newDevice(t, alphaHost, admin, "locker_controller", "L-1")

	viewGPS := s.trUser(t, "gpsviewer", map[string]string{"dev.device_management.view": "tenant", "dev.devices_gps_tracker.view": "tenant"})
	manageLocker := s.trUser(t, "lockerboss", map[string]string{
		"dev.device_management.view": "tenant", "dev.device_management.edit": "tenant", "dev.device_management.delete": "tenant",
		"dev.devices_locker_controller.manage": "tenant"})
	noClass := s.trUser(t, "noclass", map[string]string{"dev.device_management.view": "tenant"})
	noConsole := s.trUser(t, "noconsole", map[string]string{"dev.devices_gps_tracker.manage": "tenant"})

	// a caller sees only the classes they hold
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices", viewGPS, "")); got.Page.Total != 1 || got.Items[0].ID != gps.Device.ID {
		t.Errorf("gps viewer list = %+v", got)
	}
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices", manageLocker, "")); got.Page.Total != 1 || got.Items[0].ID != locker.Device.ID {
		t.Errorf("locker manager list = %+v", got)
	}
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices", noClass, "")); got.Page.Total != 0 {
		t.Errorf("no-class list = %+v", got)
	}
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices?deviceClass=locker_controller", viewGPS, "")); got.Page.Total != 0 {
		t.Errorf("filtering to a class the caller lacks must not reveal it: %+v", got)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/devices/"+locker.Device.ID, viewGPS, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, "/devices/"+gps.Device.ID, viewGPS, ""), http.StatusOK, "")
	// viewing a class is not managing it
	want(t, s.do(http.MethodPatch, alphaHost, "/devices/"+gps.Device.ID, viewGPS, `{"name":"x"}`), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodPost, alphaHost, "/devices", viewGPS, deviceBody("gps_tracker", "G-2")), http.StatusForbidden, "permission_denied")
	// the console permission opens the operation; the class permission decides the class
	want(t, s.do(http.MethodPost, alphaHost, "/devices", manageLocker, deviceBody("gps_tracker", "G-3")), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodPost, alphaHost, "/devices", manageLocker, deviceBody("locker_controller", "L-2")), http.StatusCreated, "")
	want(t, s.do(http.MethodPost, alphaHost, "/devices/"+gps.Device.ID+"/rotate-key", manageLocker, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPost, alphaHost, "/devices/"+locker.Device.ID+"/rotate-key", manageLocker, ""), http.StatusOK, "")
	want(t, s.do(http.MethodDelete, alphaHost, "/devices/"+gps.Device.ID, manageLocker, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodGet, alphaHost, "/devices", noConsole, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodPost, alphaHost, "/devices", noConsole, deviceBody("gps_tracker", "G-4")), http.StatusForbidden, "permission_denied")
	if rec := s.do(http.MethodGet, alphaHost, "/devices", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a token = %d", rec.Code)
	}
	// the gps device survived every refused call and its key still works
	if !s.deviceKeyActive(t, "alpha", gps.APIKey) {
		t.Error("gps key was revoked by a refused call")
	}
}

func TestDeviceValidationDuplicateSerialAndHealth(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	made := s.newDevice(t, alphaHost, admin, "tap_reader", "Tap-1")

	want(t, s.do(http.MethodPost, alphaHost, "/devices", admin, deviceBody("tap_reader", "tap-1")), http.StatusConflict, "duplicate_serial")
	want(t, s.do(http.MethodPost, alphaHost, "/devices", admin, deviceBody("tap_reader", " TAP-1 ")), http.StatusConflict, "duplicate_serial")
	for name, body := range map[string]string{
		"unknown class": deviceBody("toaster", "S-1"),
		"blank vendor":  `{"deviceClass":"pos_terminal","vendor":" ","model":"M","serial":"S-2","name":"n"}`,
		"long serial":   deviceBody("pos_terminal", strings.Repeat("s", 101)),
		"bad status":    `{"deviceClass":"pos_terminal","vendor":"V","model":"M","serial":"S-3","name":"n","status":"broken"}`,
		"no body":       ``,
	} {
		if rec := s.do(http.MethodPost, alphaHost, "/devices", admin, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d %s", name, rec.Code, rec.Body)
		}
	}
	want(t, s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"name":"  "}`), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodGet, alphaHost, "/devices?deviceClass=toaster", admin, ""), http.StatusBadRequest, "validation_failed")
	want(t, s.do(http.MethodGet, alphaHost, "/devices?status=broken", admin, ""), http.StatusBadRequest, "validation_failed")
	// a change keeps the class and serial; an unchanged serial is not a duplicate of itself
	rec := s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"name":"Gate tap","location":"Bus 4"}`)
	want(t, rec, http.StatusOK, "")
	if got := decode[deviceOut](t, rec); got.DeviceClass != "tap_reader" || got.Serial != "Tap-1" {
		t.Errorf("after patch = %+v", got)
	}
	// a deleted device frees its serial
	want(t, s.do(http.MethodDelete, alphaHost, "/devices/"+made.Device.ID, admin, ""), http.StatusNoContent, "")
	want(t, s.do(http.MethodPost, alphaHost, "/devices", admin, deviceBody("tap_reader", "Tap-1")), http.StatusCreated, "")

	// health comes from the last heartbeat against the window
	other := s.newDevice(t, alphaHost, admin, "pos_terminal", "P-1")
	for offset, health := range map[time.Duration]string{time.Minute: "online", devices.HeartbeatWindow + time.Minute: "stale"} {
		if _, err := s.adm.Exec(bg, `UPDATE devices SET last_seen_at = now() - $2::interval WHERE id = $1::uuid`, other.Device.ID, offset.String()); err != nil {
			t.Fatal(err)
		}
		if got := decode[deviceOut](t, s.do(http.MethodGet, alphaHost, "/devices/"+other.Device.ID, admin, "")).Health; got != health {
			t.Errorf("last seen %v ago: health = %s, want %s", offset, got, health)
		}
	}
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices?deviceClass=pos_terminal&status=enabled&q=p-1", admin, "")); got.Page.Total != 1 {
		t.Errorf("filtered list = %+v", got)
	}
}

func TestDevicesAreNotFoundWhenTheModuleIsOff(t *testing.T) {
	s := newUsersStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	want(t, s.do(http.MethodGet, alphaHost, "/devices", admin, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPost, alphaHost, "/devices", admin, deviceBody("gps_tracker", "G-1")), http.StatusNotFound, "not_found")
}

func TestDefaultRolesGetTheDeviceGrantsFromTheModuleSpec(t *testing.T) {
	s := newDeviceStack(t)
	// managers get the console wildcard and each class pair by name (no dev.*.*); the Principal views every class
	manager := []string{"dev.device_management.*"}
	for _, c := range devices.Classes {
		manager = append(manager, "dev.devices_"+c+".view", "dev.devices_"+c+".manage")
	}
	grants := map[string][]string{"transport_manager": manager, "warden": manager, "principal": {"dev.*.view"}}
	for role, codes := range grants {
		for _, code := range codes {
			var n int
			if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id AND r.tenant_id = rp.tenant_id
				WHERE r.tenant_id = $1 AND r.template_code = $2 AND rp.permission_code = $3 AND rp.scope = 'tenant'`, s.tenant["alpha"], role, code).Scan(&n); err != nil || n != 1 {
				t.Errorf("%s grant %s = %d (%v)", role, code, n, err)
			}
		}
		var total int
		if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_template_permissions WHERE template_code = $1 AND permission_code LIKE 'dev.%'`, role).Scan(&total); err != nil || total != len(codes) {
			t.Errorf("%s template has %d device grants, want exactly %d (%v)", role, total, len(codes), err)
		}
	}
	var others int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM role_template_permissions WHERE permission_code LIKE 'dev.%' AND template_code NOT IN ('admin', 'transport_manager', 'warden', 'principal')`).Scan(&others); err != nil || others != 0 {
		t.Errorf("other templates with device grants = %d (%v)", others, err)
	}
}

func TestDeviceHealthBoundaries(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) *time.Time { x := now.Add(-d); return &x }
	for _, c := range []struct {
		seen *time.Time
		want string
	}{{nil, "never_seen"}, {ago(0), "online"}, {ago(devices.HeartbeatWindow), "online"}, {ago(devices.HeartbeatWindow + time.Second), "stale"}} {
		if got := devices.Health(c.seen, now); got != c.want {
			t.Errorf("Health = %s, want %s", got, c.want)
		}
	}
}

func TestDeviceDeleteNeedsTheManagePermissionOfTheClass(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	gps := s.newDevice(t, alphaHost, admin, "gps_tracker", "DG-1")
	locker := s.newDevice(t, alphaHost, admin, "locker_controller", "DL-1")
	// may delete in the console and may only view gps
	viewer := s.trUser(t, "delviewer", map[string]string{"dev.device_management.view": "tenant", "dev.device_management.delete": "tenant", "dev.devices_gps_tracker.view": "tenant"})

	want(t, s.do(http.MethodDelete, alphaHost, "/devices/"+gps.Device.ID, viewer, ""), http.StatusForbidden, "permission_denied")
	want(t, s.do(http.MethodDelete, alphaHost, "/devices/"+locker.Device.ID, viewer, ""), http.StatusNotFound, "not_found")
	want(t, s.do(http.MethodPost, alphaHost, "/devices/"+gps.Device.ID+"/rotate-key", viewer, ""), http.StatusForbidden, "permission_denied")
	for _, d := range []deviceKeyOut{gps, locker} {
		if !s.deviceKeyActive(t, "alpha", d.APIKey) {
			t.Errorf("device %s lost its key through a refused call", d.Device.Serial)
		}
		var n int
		if err := s.adm.QueryRow(bg, `SELECT count(*) FROM devices WHERE id = $1::uuid AND deleted_at IS NULL`, d.Device.ID).Scan(&n); err != nil || n != 1 {
			t.Errorf("device %s deleted by a refused call (%v)", d.Device.Serial, err)
		}
	}
}

func TestDevicePatchCannotChangeClassOrSerial(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	made := s.newDevice(t, alphaHost, admin, "card_reader", "IMM-1")
	s.newDevice(t, alphaHost, admin, "card_reader", "IMM-2")

	rec := s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"deviceClass":"gps_tracker","serial":"IMM-2","name":"renamed"}`)
	if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest {
		t.Fatalf("patch status = %d %s", rec.Code, rec.Body)
	}
	var class, serial string
	if err := s.adm.QueryRow(bg, `SELECT device_class::text, serial FROM devices WHERE id = $1::uuid`, made.Device.ID).Scan(&class, &serial); err != nil {
		t.Fatal(err)
	}
	if class != "card_reader" || serial != "IMM-1" {
		t.Errorf("class/serial changed to %s/%s", class, serial)
	}
}

func TestDeviceListBoundsSortAndIdentifiers(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	a := s.newDevice(t, alphaHost, admin, "pos_terminal", "B-1")
	s.newDevice(t, alphaHost, admin, "pos_terminal", "A-1")

	for _, q := range []string{"page=0x", "page=-1", "pageSize=0x", "pageSize=-1", "pageSize=201", "pageSize=100000", "page=abc",
		"sort=password", "sort=name%3BDROP%20TABLE%20devices", "sort=name%20DESC,serial", "sort=-", "sort=serial'--"} {
		if rec := s.do(http.MethodGet, alphaHost, "/devices?"+q, admin, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("?%s: status = %d %s", q, rec.Code, rec.Body)
		}
	}
	// the contract's PageSize is 1..200 (components/common.yaml): 200 is accepted, 201 is refused above
	want(t, s.do(http.MethodGet, alphaHost, "/devices?pageSize=200", admin, ""), http.StatusOK, "")
	got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices?sort=-serial&pageSize=100", admin, ""))
	if len(got.Items) != 2 || got.Items[0].Serial != "B-1" {
		t.Errorf("descending by serial = %+v", got.Items)
	}
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices?page=5", admin, "")); len(got.Items) != 0 {
		t.Errorf("a page past the end = %+v", got)
	}
	if got := decode[devicePageOut](t, s.do(http.MethodGet, alphaHost, "/devices?q=%25%27%3B--", admin, "")); got.Page.Total != 0 {
		t.Errorf("a search with SQL characters matched %d", got.Page.Total)
	}
	var n int
	if err := s.adm.QueryRow(bg, `SELECT count(*) FROM devices`).Scan(&n); err != nil || n != 2 {
		t.Errorf("devices table = %d (%v)", n, err)
	}
	// a malformed or unknown id never reaches the database
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		if rec := s.do(method, alphaHost, "/devices/not-a-uuid", admin, `{"name":"x"}`); rec.Code != http.StatusBadRequest {
			t.Errorf("%s malformed id: status = %d %s", method, rec.Code, rec.Body)
		}
	}
	if rec := s.do(http.MethodPost, alphaHost, "/devices/not-a-uuid/rotate-key", admin, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("rotate malformed id: status = %d", rec.Code)
	}
	want(t, s.do(http.MethodGet, alphaHost, "/devices/00000000-0000-0000-0000-000000000000", admin, ""), http.StatusNotFound, "not_found")
	_ = a
}

func TestDeviceKeyRotatedWhileDisabledStaysInactiveUntilEnabled(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)
	made := s.newDevice(t, alphaHost, admin, "attendance_terminal", "DIS-1")
	want(t, s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"status":"disabled"}`), http.StatusOK, "")
	rec := s.do(http.MethodPost, alphaHost, "/devices/"+made.Device.ID+"/rotate-key", admin, "")
	want(t, rec, http.StatusOK, "")
	fresh := decode[deviceKeyOut](t, rec)
	if fresh.Device.Status != "disabled" {
		t.Errorf("rotation changed the status to %s", fresh.Device.Status)
	}
	if s.deviceKeyActive(t, "alpha", made.APIKey) || s.deviceKeyActive(t, "alpha", fresh.APIKey) {
		t.Error("a key works while the device is disabled")
	}
	want(t, s.do(http.MethodPatch, alphaHost, "/devices/"+made.Device.ID, admin, `{"status":"enabled"}`), http.StatusOK, "")
	if s.deviceKeyActive(t, "alpha", made.APIKey) || !s.deviceKeyActive(t, "alpha", fresh.APIKey) {
		t.Error("after enabling, only the newest key must work")
	}
}

// A rotation racing a delete must never leave a live key on a deleted device, and rotating a deleted device is 404.
func TestDeviceRotateVersusDeleteLeavesNoLiveKey(t *testing.T) {
	s := newDeviceStack(t)
	admin := s.signIn(t, alphaHost, "admin", password)

	gone := s.newDevice(t, alphaHost, admin, "pos_terminal", "RD-GONE")
	want(t, s.do(http.MethodDelete, alphaHost, "/devices/"+gone.Device.ID, admin, ""), http.StatusNoContent, "")
	want(t, s.do(http.MethodPost, alphaHost, "/devices/"+gone.Device.ID+"/rotate-key", admin, ""), http.StatusNotFound, "not_found")

	// Deterministic race: a delete is in flight (row locked, not yet committed) when the rotation starts. The
	// rotation must wait for the lock, then see the device is deleted and answer 404.
	d := s.newDevice(t, alphaHost, admin, "pos_terminal", "RD-RACE")
	ctx := context.Background()
	tx, err := s.adm.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE devices SET deleted_at = now() WHERE id::text = $1`, d.Device.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE device_credentials SET revoked_at = now() WHERE device_id::text = $1 AND revoked_at IS NULL`, d.Device.ID); err != nil {
		t.Fatal(err)
	}
	codes := make(chan int, 1)
	go func() {
		codes <- s.do(http.MethodPost, alphaHost, "/devices/"+d.Device.ID+"/rotate-key", admin, "").Code
	}()
	time.Sleep(500 * time.Millisecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if code := <-codes; code != http.StatusNotFound {
		t.Errorf("rotate racing a delete = %d, want 404", code)
	}
	var raced int
	if err := s.adm.QueryRow(ctx, `SELECT count(*) FROM device_credentials WHERE device_id::text = $1 AND revoked_at IS NULL`, d.Device.ID).Scan(&raced); err != nil || raced != 0 {
		t.Fatalf("deleted device has %d live credentials (%v)", raced, err)
	}
	var live int
	if err := s.adm.QueryRow(context.Background(), `SELECT count(*) FROM device_credentials WHERE device_id::text = $1 AND revoked_at IS NULL`, gone.Device.ID).Scan(&live); err != nil || live != 0 {
		t.Errorf("rotate on a deleted device left %d live credentials (%v)", live, err)
	}
}
