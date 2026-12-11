// Package profile is a staff member's own profile (STF-02, CTO defaults A-39). The staff member reads it and changes
// the fields they own; everything else is read-only and comes from the account (legal name, login email, roles) or
// from staff records that do not exist yet (staff type, employee code, joining date: null until they do).
//
// Whose profile is always the userID argument; the API passes the signed-in account, so no one reaches another
// person's profile through it. Every read and every change is audited; the audit keeps the names of the changed
// fields, never their values.
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// MaxEmergencyContacts is how many emergency contacts a staff member may keep (CTO default A-39).
const MaxEmergencyContacts = 3

// SelfEditFields are the JSON fields a staff member may change; any other field in a change is refused.
var SelfEditFields = []string{"preferredName", "personalPhone", "personalEmail", "address", "emergencyContacts"}

// ErrNotFound is returned when the account does not exist (or was removed).
var ErrNotFound = errors.New("profile: not found")

// Contact is one emergency contact.
type Contact struct {
	Name     string `json:"name"`
	Relation string `json:"relation"`
	Phone    string `json:"phone"`
}

// Profile is what a staff member sees about themself.
type Profile struct {
	UserID       string
	LegalName    string
	LoginEmail   *string
	Roles        []string
	StaffType    *string // staff records (HRP, ACA-19) do not exist yet: always nil for now
	EmployeeCode *string // same
	JoinedOn     *time.Time

	PreferredName     *string
	PersonalPhone     *string
	PersonalEmail     *string
	Address           *string
	EmergencyContacts []Contact
}

// Change is a change to the self-edit fields. A nil field keeps its value; an empty string clears it;
// EmergencyContacts, when set, replaces the whole list.
type Change struct {
	PreferredName     *string
	PersonalPhone     *string
	PersonalEmail     *string
	Address           *string
	EmergencyContacts *[]Contact
}

// Service reads and changes staff profiles.
type Service struct {
	DB tenancy.Beginner
}

// Get returns userID's profile and records the read.
func (s Service) Get(ctx context.Context, a audit.Actor, userID string) (Profile, error) {
	var p Profile
	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if p, err = load(ctx, tx, userID, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, a, audit.Entry{Action: "staff_profile.view", ResourceType: "user", ResourceID: userID})
	})
	return p, err
}

// Update applies a change to userID's self-edit fields and returns the profile. Nothing changes when a value is wrong.
func (s Service) Update(ctx context.Context, a audit.Actor, userID string, c Change) (Profile, error) {
	c, err := normalise(c)
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	err = tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := load(ctx, tx, userID, true)
		if err != nil {
			return err
		}
		changed := []string{}
		set := func(name string, dst **string, v *string) {
			if v == nil {
				return
			}
			next := v
			if *v == "" {
				next = nil
			}
			if !sameString(*dst, next) {
				changed = append(changed, name)
			}
			*dst = next
		}
		set("preferredName", &cur.PreferredName, c.PreferredName)
		set("personalPhone", &cur.PersonalPhone, c.PersonalPhone)
		set("personalEmail", &cur.PersonalEmail, c.PersonalEmail)
		set("address", &cur.Address, c.Address)
		if c.EmergencyContacts != nil {
			if !sameContacts(cur.EmergencyContacts, *c.EmergencyContacts) {
				changed = append(changed, "emergencyContacts")
			}
			cur.EmergencyContacts = *c.EmergencyContacts
		}
		if len(changed) > 0 {
			contacts, err := json.Marshal(cur.EmergencyContacts)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO staff_profiles (tenant_id, user_id, preferred_name, personal_phone, personal_email, address, emergency_contacts, updated_by)
				VALUES (app_current_tenant(), $1::uuid, $2, $3, $4, $5, $6::jsonb, NULLIF($7, '')::uuid)
				ON CONFLICT (tenant_id, user_id) WHERE deleted_at IS NULL DO UPDATE SET
					preferred_name = EXCLUDED.preferred_name, personal_phone = EXCLUDED.personal_phone,
					personal_email = EXCLUDED.personal_email, address = EXCLUDED.address,
					emergency_contacts = EXCLUDED.emergency_contacts, updated_by = EXCLUDED.updated_by`,
				userID, cur.PreferredName, cur.PersonalPhone, cur.PersonalEmail, cur.Address, string(contacts), a.UserID); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, a, audit.Entry{Action: "staff_profile.update", ResourceType: "user", ResourceID: userID,
				After: map[string][]string{"fields": changed}}); err != nil {
				return err
			}
		}
		p = cur
		return nil
	})
	return p, err
}

// load reads the account and its profile row (if any); forUpdate locks the account so two changes do not interleave.
func load(ctx context.Context, tx pgx.Tx, userID string, forUpdate bool) (Profile, error) {
	p := Profile{UserID: userID, Roles: []string{}, EmergencyContacts: []Contact{}}
	if _, err := uuid.Parse(userID); err != nil {
		return p, ErrNotFound
	}
	sql := `SELECT u.display_name, u.email::text FROM users u WHERE u.id = $1::uuid AND u.deleted_at IS NULL`
	if forUpdate {
		sql += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, sql, userID).Scan(&p.LegalName, &p.LoginEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	rows, err := tx.Query(ctx, `SELECT r.name FROM user_roles ur
		JOIN roles r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL
		WHERE ur.user_id = $1::uuid AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now())
		ORDER BY lower(r.name)`, userID)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return p, err
		}
		p.Roles = append(p.Roles, name)
	}
	if err := rows.Err(); err != nil {
		return p, err
	}
	rows.Close()
	var contacts []byte
	err = tx.QueryRow(ctx, `SELECT preferred_name, personal_phone, personal_email, address, emergency_contacts
		FROM staff_profiles WHERE user_id = $1::uuid AND deleted_at IS NULL`, userID).
		Scan(&p.PreferredName, &p.PersonalPhone, &p.PersonalEmail, &p.Address, &contacts)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(contacts, &p.EmergencyContacts); err != nil {
		return p, err
	}
	return p, nil
}

// normalise trims the values and checks them; an empty string (after trimming) means "clear".
func normalise(c Change) (Change, error) {
	var errs crud.FieldErrors
	text := func(field string, v *string, max int, msg string) *string {
		if v == nil {
			return nil
		}
		t := strings.TrimSpace(*v)
		if utf8.RuneCountInString(t) > max || hasControl(t) {
			errs.Add(field, "invalid", msg)
		}
		return &t
	}
	c.PreferredName = text("preferredName", c.PreferredName, 100, "Use up to 100 characters.")
	c.Address = text("address", c.Address, 500, "Use up to 500 characters.")
	if c.PersonalPhone = text("personalPhone", c.PersonalPhone, 20, "Enter a phone number."); c.PersonalPhone != nil && *c.PersonalPhone != "" && !ValidPhone(*c.PersonalPhone) {
		errs.Add("personalPhone", "invalid", "Enter a phone number.")
	}
	if c.PersonalEmail = text("personalEmail", c.PersonalEmail, 254, "Enter an email address."); c.PersonalEmail != nil && *c.PersonalEmail != "" && !validEmail(*c.PersonalEmail) {
		errs.Add("personalEmail", "invalid", "Enter an email address.")
	}
	if c.EmergencyContacts != nil {
		list := make([]Contact, len(*c.EmergencyContacts))
		if len(list) > MaxEmergencyContacts {
			errs.Add("emergencyContacts", "too_many", "Add at most "+strconv.Itoa(MaxEmergencyContacts)+" emergency contacts.")
		}
		for i, ec := range *c.EmergencyContacts {
			at := "emergencyContacts[" + strconv.Itoa(i) + "]."
			ec = Contact{Name: strings.TrimSpace(ec.Name), Relation: strings.TrimSpace(ec.Relation), Phone: strings.TrimSpace(ec.Phone)}
			if n := utf8.RuneCountInString(ec.Name); n < 1 || n > 100 || hasControl(ec.Name) {
				errs.Add(at+"name", "invalid", "Give the contact's name (up to 100 characters).")
			}
			if n := utf8.RuneCountInString(ec.Relation); n < 1 || n > 40 || hasControl(ec.Relation) {
				errs.Add(at+"relation", "invalid", "Say how they are related to you (up to 40 characters).")
			}
			if !ValidPhone(ec.Phone) {
				errs.Add(at+"phone", "invalid", "Enter a phone number.")
			}
			list[i] = ec
		}
		c.EmergencyContacts = &list
	}
	if len(errs) > 0 {
		return c, errs
	}
	return c, nil
}

// ValidPhone accepts 7 to 20 characters of digits, spaces, "+" (first only), "-", "(" and ")", with at least 7 digits.
// It matches the staff_profiles check constraint.
func ValidPhone(s string) bool {
	if n := len(s); n < 7 || n > 20 {
		return false
	}
	digits := 0
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' && i == 0, r == ' ', r == '-', r == '(', r == ')':
		default:
			return false
		}
	}
	return digits >= 7
}

func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254
}

func hasControl(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\n') || r == 0x7f {
			return true
		}
	}
	return false
}

func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameContacts(a, b []Contact) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
