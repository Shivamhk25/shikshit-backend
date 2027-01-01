// Package devices implements the device registry and device credentials (DEV-01 slice A, DEV-03 management API).
//
// A device is school hardware of one class (GPS tracker, attendance terminal, card reader, locker controller, POS
// terminal, tap reader). It has at most one active API key. The key is 32 random bytes, shown once when the device is
// registered or its key is rotated, and only its SHA-256 is stored. The audit trail keeps the device id, class,
// serial and status and the action; it never holds a key.
//
// Access is per class: every call takes the classes the caller may view and manage. A device of another class is
// reported as not found; a device the caller may view but not manage is ErrClassNotAllowed.
package devices

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// HeartbeatWindow is how long after its last heartbeat a device still counts as online. BUSINESS DEFAULT, NOT
// CONFIRMED: the founder must decide the window (it may differ per device class). It is defined here only; the health
// shown by the API comes from Health.
const HeartbeatWindow = 5 * time.Minute

// Health values.
const (
	HealthOnline    = "online"
	HealthStale     = "stale"
	HealthNeverSeen = "never_seen"
)

// Health says how a device is doing from the time it was last seen.
func Health(lastSeen *time.Time, now time.Time) string {
	switch {
	case lastSeen == nil:
		return HealthNeverSeen
	case now.Sub(*lastSeen) <= HeartbeatWindow:
		return HealthOnline
	}
	return HealthStale
}

// Classes and Statuses are the allowed values.
var (
	Classes  = []string{"gps_tracker", "attendance_terminal", "card_reader", "locker_controller", "pos_terminal", "tap_reader"}
	Statuses = []string{"enabled", "disabled"}
)

// ErrNotFound is returned when the device does not exist in this institute or is of a class the caller may not view.
var ErrNotFound = resource.ErrNotFound

// ErrClassNotAllowed is returned when the caller may view the device's class but not manage it.
var ErrClassNotAllowed = errors.New("devices: class not allowed")

// ErrDuplicateSerial is returned when another live device of the institute has the same serial.
var ErrDuplicateSerial = errors.New("devices: duplicate serial")

// Rights are the device classes the caller may view and manage (from the per-class permissions).
type Rights struct{ View, Manage []string }

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// CanView reports whether the class may be seen (managing a class includes seeing it).
func (r Rights) CanView(class string) bool { return has(r.View, class) || has(r.Manage, class) }

// CanManage reports whether the class may be changed.
func (r Rights) CanManage(class string) bool { return has(r.Manage, class) }

func (r Rights) visible() []string {
	out := []string{}
	for _, c := range Classes {
		if r.CanView(c) {
			out = append(out, c)
		}
	}
	return out
}

// Device is a registered device as the API shows it.
type Device struct {
	ID          string     `json:"id"`
	DeviceClass string     `json:"deviceClass"`
	Vendor      string     `json:"vendor"`
	Model       string     `json:"model"`
	Serial      string     `json:"serial"`
	Name        string     `json:"name"`
	Location    *string    `json:"location"`
	Status      string     `json:"status"`
	LastSeenAt  *time.Time `json:"lastSeenAt"`
	KeyPrefix   *string    `json:"keyPrefix"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

// Input is what registration accepts (and what the store writes on an update).
type Input struct {
	DeviceClass, Vendor, Model, Serial, Name string
	Location                                 *string
	Status                                   string
}

// Patch changes some fields. A nil field is left as it is; an empty Location clears it.
type Patch struct{ Vendor, Model, Name, Location, Status *string }

// Filter narrows a list.
type Filter struct{ DeviceClass, Status string }

// SortKeys are the sort keys clients may use.
var SortKeys = crud.Sorts{"name": "name", "deviceClass": "device_class", "serial": "serial", "status": "status", "lastSeenAt": "last_seen_at", "createdAt": "created_at"}

// DefaultSort lists devices by name.
const DefaultSort = "name"

const table = "devices"

const columns = `id::text, device_class::text, vendor, model, serial, name, location, status, last_seen_at,
	(SELECT c.key_prefix FROM device_credentials c WHERE c.tenant_id = devices.tenant_id AND c.device_id = devices.id AND c.revoked_at IS NULL),
	created_at, updated_at`

func scan(r resource.Scanner) (Device, error) {
	var d Device
	err := r.Scan(&d.ID, &d.DeviceClass, &d.Vendor, &d.Model, &d.Serial, &d.Name, &d.Location, &d.Status, &d.LastSeenAt, &d.KeyPrefix, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

// Normalise trims and validates one device.
func Normalise(in Input) (Input, error) {
	var errs crud.FieldErrors
	in.DeviceClass = strings.TrimSpace(in.DeviceClass)
	in.Vendor, in.Model, in.Serial, in.Name = strings.TrimSpace(in.Vendor), strings.TrimSpace(in.Model), strings.TrimSpace(in.Serial), strings.TrimSpace(in.Name)
	in.Location = crud.TrimPtr(in.Location)
	if in.Status = strings.TrimSpace(in.Status); in.Status == "" {
		in.Status = "enabled"
	}
	errs.Choice("deviceClass", in.DeviceClass, Classes...)
	errs.Choice("status", in.Status, Statuses...)
	errs.Required("vendor", "a vendor", in.Vendor, 100)
	errs.Required("model", "a model", in.Model, 100)
	errs.Required("serial", "a serial number", in.Serial, 100)
	errs.Required("name", "a name", in.Name, 150)
	errs.Optional("location", "location", in.Location, 200)
	return in, errs.OrNil()
}

var spec = resource.Spec[Device, Input]{
	Table: table, Action: "devices", ResourceType: "device",
	Columns: columns, Scan: scan, ID: func(d Device) string { return d.ID },
	WriteColumns: []string{"device_class", "vendor", "model", "serial", "name", "location", "status"},
	Args: func(in Input) []any {
		return []any{in.DeviceClass, in.Vendor, in.Model, in.Serial, in.Name, in.Location, in.Status}
	},
	SearchColumns: []string{"name", "serial", "vendor", "model", "location"},
	Sorts:         SortKeys, DefaultSort: DefaultSort,
	Normalise: Normalise,
	// The trail keeps the device, never anything about its key.
	AuditView: func(d Device) any {
		return map[string]any{"id": d.ID, "deviceClass": d.DeviceClass, "serial": d.Serial, "status": d.Status}
	},
}

// Service reads and writes devices and their credentials.
type Service struct{ DB tenancy.Beginner }

func (s Service) store() resource.Store[Device, Input] {
	return resource.Store[Device, Input]{DB: s.DB, Spec: spec}
}

// NewKey makes a device key: 32 random bytes in hex, with a fixed prefix so a leaked key is easy to recognise. The
// prefix stored for display is the first 12 characters.
func NewKey() (key string, prefix string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	key = "shd_" + hex.EncodeToString(b)
	return key, key[:12], nil
}

// KeyHash is the SHA-256 of a key, as stored.
func KeyHash(key string) []byte {
	h := sha256.Sum256([]byte(key))
	return h[:]
}

func mapErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "devices_serial_uq" {
		return ErrDuplicateSerial
	}
	return err
}

// issue revokes the device's active key (if any) and stores the hash of a new one. The caller holds the row lock.
func issue(ctx context.Context, tx pgx.Tx, tenantID, deviceID string) (string, error) {
	key, prefix, err := NewKey()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE device_credentials SET revoked_at = now() WHERE device_id::text = $1 AND revoked_at IS NULL`, deviceID); err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO device_credentials (tenant_id, device_id, key_prefix, key_hash) VALUES ($1, $2, $3, $4)`, tenantID, deviceID, prefix, KeyHash(key))
	return key, err
}

func filterConds(f Filter, r Rights) []resource.Cond {
	conds := []resource.Cond{{SQL: "device_class::text = ANY(?)", Args: []any{r.visible()}}}
	if f.DeviceClass != "" {
		conds = append(conds, resource.Cond{SQL: "device_class::text = ?", Args: []any{f.DeviceClass}})
	}
	if f.Status != "" {
		conds = append(conds, resource.Cond{SQL: "status = ?", Args: []any{f.Status}})
	}
	return conds
}

// List returns one page of the devices of the classes the caller may view.
func (s Service) List(ctx context.Context, q crud.ListQuery, f Filter, r Rights) (crud.Page[Device], error) {
	return s.store().List(ctx, q, filterConds(f, r)...)
}

// Get returns one device the caller may view.
func (s Service) Get(ctx context.Context, id string, r Rights) (Device, error) {
	d, err := s.store().Get(ctx, id)
	if err != nil {
		return d, err
	}
	if !r.CanView(d.DeviceClass) {
		return Device{}, ErrNotFound
	}
	return d, nil
}

// load reads a device for a write: not found when the class is not visible, ErrClassNotAllowed when not manageable.
func (s Service) load(ctx context.Context, tx pgx.Tx, id string, r Rights) (Device, error) {
	d, err := s.store().GetIn(ctx, tx, id)
	if err != nil {
		return d, err
	}
	if !r.CanView(d.DeviceClass) {
		return Device{}, ErrNotFound
	}
	if !r.CanManage(d.DeviceClass) {
		return Device{}, ErrClassNotAllowed
	}
	return d, nil
}

// Create registers a device and issues its first key, which is returned once.
func (s Service) Create(ctx context.Context, a audit.Actor, in Input, r Rights) (Device, string, error) {
	in, err := Normalise(in)
	if err != nil {
		return Device{}, "", err
	}
	if !r.CanManage(in.DeviceClass) {
		return Device{}, "", ErrClassNotAllowed
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Device{}, "", tenancy.ErrNoTenant
	}
	var d Device
	var key string
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		created, err := s.store().CreateIn(ctx, tx, a, in)
		if err != nil {
			return mapErr(err)
		}
		if key, err = issue(ctx, tx, t.ID, created.ID); err != nil {
			return err
		}
		d, err = s.store().GetIn(ctx, tx, created.ID)
		return err
	})
	return d, key, err
}

// Update changes the fields in the patch. The class and serial never change.
func (s Service) Update(ctx context.Context, a audit.Actor, id string, p Patch, r Rights) (Device, error) {
	var out Device
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.load(ctx, tx, id, r)
		if err != nil {
			return err
		}
		in := Input{DeviceClass: cur.DeviceClass, Vendor: cur.Vendor, Model: cur.Model, Serial: cur.Serial, Name: cur.Name, Location: cur.Location, Status: cur.Status}
		for _, f := range []struct {
			dst *string
			v   *string
		}{{&in.Vendor, p.Vendor}, {&in.Model, p.Model}, {&in.Name, p.Name}, {&in.Status, p.Status}} {
			if f.v != nil {
				*f.dst = *f.v
			}
		}
		if p.Location != nil {
			in.Location = p.Location
		}
		if out, err = s.store().UpdateIn(ctx, tx, a, id, in); err != nil {
			return mapErr(err)
		}
		return nil
	})
	return out, err
}

// Delete soft-deletes a device and revokes its key, so both stop working together.
func (s Service) Delete(ctx context.Context, a audit.Actor, id string, r Rights) error {
	return tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.load(ctx, tx, id, r); err != nil {
			return err
		}
		if err := s.store().DeleteIn(ctx, tx, a, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE device_credentials SET revoked_at = now() WHERE device_id::text = $1 AND revoked_at IS NULL`, id)
		return err
	})
}

// RotateKey revokes the device's key and issues a new one, returned once. The audit row names the device, never a key.
func (s Service) RotateKey(ctx context.Context, a audit.Actor, id string, r Rights) (Device, string, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Device{}, "", tenancy.ErrNoTenant
	}
	var d Device
	var key string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.load(ctx, tx, id, r)
		if err != nil {
			return err
		}
		// serialise with a concurrent rotation of the same device
		// and lock the live row, so a concurrent Delete cannot leave a live key on a deleted device
		var locked int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM devices WHERE id::text = $1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if key, err = issue(ctx, tx, t.ID, id); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, a, audit.Entry{Action: "devices.rotate_key", ResourceType: "device", ResourceID: id,
			After: map[string]any{"id": id, "deviceClass": cur.DeviceClass, "serial": cur.Serial}}); err != nil {
			return err
		}
		d, err = s.store().GetIn(ctx, tx, id)
		return err
	})
	return d, key, err
}

// KeyActive reports which device of the institute a key belongs to, if the key is the device's current one and the
// device is enabled and not deleted. The gateway (slice B) uses it; it is tenant-scoped like every other read.
func (s Service) KeyActive(ctx context.Context, key string) (string, bool, error) {
	var id string
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT d.id::text FROM device_credentials c JOIN devices d ON d.tenant_id = c.tenant_id AND d.id = c.device_id
			WHERE c.key_hash = $1 AND c.revoked_at IS NULL AND d.deleted_at IS NULL AND d.status = 'enabled'`, KeyHash(key)).Scan(&id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}
