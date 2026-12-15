package authz

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// ErrUnknownUser is returned when the user does not exist in the institute or is not active.
var ErrUnknownUser = errors.New("authz: unknown or inactive user")

// Access is a user's resolved access inside one institute.
type Access struct {
	UserID, UserName string
	// PersonType and PersonID are the account's person link (users.person_type, users.person_id); nil without one.
	PersonType, PersonID *string
	Tenant               tenancy.Tenant
	Modules              []string // enabled, sorted
	Effective            Effective
	Home                 string // workspace the user lands in: "admin", or the code of their most senior role
	Screens              []Screen
	Version              int64 // users.access_version
	// Base is the access without delegations (IAM-06). Only Base may be lent on, so a delegation cannot be passed on.
	// Delegated is true when a delegation currently adds permissions; DelegatedUntil is the earliest end among them.
	Base           Effective
	Delegated      bool
	DelegatedUntil time.Time
}

// Service resolves access from the database.
type Service struct{ DB tenancy.Beginner }

// Resolve loads the user's roles, overrides, assignments and the institute's modules in one transaction bound to
// the institute (row-level security applies) and computes the effective access.
func (s Service) Resolve(ctx context.Context, userID string) (Access, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Access{}, tenancy.ErrNoTenant
	}
	a := Access{UserID: userID, Tenant: t}
	in := Inputs{EnabledModules: map[string]bool{}}
	bestRank, home := 1<<30, "member"

	err := tenancy.WithTenantTx(ctx, s.DB, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT display_name, status, access_version, person_type, person_id::text FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).
			Scan(&a.UserName, &status, &a.Version, &a.PersonType, &a.PersonID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != "active") {
			return ErrUnknownUser
		}
		if err != nil {
			return err
		}

		// The tenant in the context comes from the (briefly cached) host lookup; read the brand fresh so a new accent
		// or preset reaches everyone as soon as their access version changes.
		var brand map[string]any
		if err := tx.QueryRow(ctx, `SELECT brand FROM tenants WHERE id = app_current_tenant()`).Scan(&brand); err == nil {
			a.Tenant.Brand = brand
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		if err := collect(ctx, tx, `SELECT module_code FROM tenant_modules WHERE enabled`, func(r pgx.Rows) error {
			var m string
			if err := r.Scan(&m); err != nil {
				return err
			}
			in.EnabledModules[m] = true
			return nil
		}); err != nil {
			return err
		}
		if err := collect(ctx, tx, `SELECT code FROM permissions`, func(r pgx.Rows) error {
			var c string
			if err := r.Scan(&c); err != nil {
				return err
			}
			in.Catalog = append(in.Catalog, c)
			return nil
		}); err != nil {
			return err
		}

		onRole := func(roleCode string, system bool, rank int) {
			if system {
				rank = -1 // the Admin role always defines the workspace
			}
			if rank < bestRank {
				bestRank, home = rank, roleCode
			}
		}
		if err := loadPrincipal(ctx, tx, userID, &in, onRole); err != nil {
			return err
		}
		return s.addDelegations(ctx, tx, userID, &in, &a)
	})
	if err != nil {
		return Access{}, err
	}

	a.Effective = Compute(in)
	if a.Base.Permissions == nil {
		a.Base = a.Effective // no delegation applies
	}
	for m := range in.EnabledModules {
		a.Modules = append(a.Modules, m)
	}
	sort.Strings(a.Modules)
	a.Screens = Visible(a.Effective, in.EnabledModules)
	a.Home = home
	return a, nil
}

func collect(ctx context.Context, tx pgx.Tx, sql string, each func(pgx.Rows) error, args ...any) error {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// loadPrincipal reads one user's role grants (inside their window), overrides and scope assignments into in. onRole,
// when set, sees each granted role (code, system flag, template rank) to pick the home workspace.
func loadPrincipal(ctx context.Context, tx pgx.Tx, userID string, in *Inputs, onRole func(code string, system bool, rank int)) error {
	if err := collect(ctx, tx, `
		SELECT rp.permission_code, rp.scope, r.code, r.is_system, COALESCE(rt.sort_order, 1000)
		FROM user_roles ur
		JOIN roles r ON r.tenant_id = ur.tenant_id AND r.id = ur.role_id AND r.deleted_at IS NULL
		JOIN role_permissions rp ON rp.tenant_id = r.tenant_id AND rp.role_id = r.id
		LEFT JOIN role_templates rt ON rt.code = r.template_code
		WHERE ur.user_id = $1 AND ur.starts_at <= now() AND (ur.ends_at IS NULL OR ur.ends_at > now())`, func(r pgx.Rows) error {
		var g Grant
		var roleCode string
		var system bool
		var rank int
		if err := r.Scan(&g.Pattern, &g.Scope, &roleCode, &system, &rank); err != nil {
			return err
		}
		in.Grants = append(in.Grants, g)
		if onRole != nil {
			onRole(roleCode, system, rank)
		}
		return nil
	}, userID); err != nil {
		return err
	}
	if err := collect(ctx, tx, `
		SELECT permission_code, effect, scope FROM user_permission_overrides
		WHERE user_id = $1 AND (expires_at IS NULL OR expires_at > now())`, func(r pgx.Rows) error {
		var o Override
		if err := r.Scan(&o.Pattern, &o.Effect, &o.Scope); err != nil {
			return err
		}
		in.Overrides = append(in.Overrides, o)
		return nil
	}, userID); err != nil {
		return err
	}
	return collect(ctx, tx, `
		SELECT scope_type, scope_ref FROM scope_assignments
		WHERE user_id = $1 AND starts_at <= now() AND (ends_at IS NULL OR ends_at > now())`, func(r pgx.Rows) error {
		var as Assignment
		if err := r.Scan(&as.Type, &as.Ref); err != nil {
			return err
		}
		in.Assignments = append(in.Assignments, as)
		return nil
	}, userID)
}

// addDelegations adds the permissions lent to the user (IAM-06). A lent permission counts only while the clock says
// the delegation is running (checked here, on every resolution, never by a job) and only if the grantor, who must
// still be an active user, currently holds that permission at that scope through their own roles. The grantor's
// own delegations are not counted, so a delegation cannot be passed on. Base is computed before anything is added.
func (s Service) addDelegations(ctx context.Context, tx pgx.Tx, userID string, in *Inputs, a *Access) error {
	type lent struct {
		grantor, pattern, scope string
		ends                    time.Time
	}
	var all []lent
	if err := collect(ctx, tx, `
		SELECT d.grantor_id::text, rp.permission_code, rp.scope, d.ends_at
		FROM access_delegations d
		JOIN users g ON g.tenant_id = d.tenant_id AND g.id = d.grantor_id AND g.deleted_at IS NULL AND g.status = 'active'
		JOIN roles r ON r.tenant_id = d.tenant_id AND r.id = d.role_id AND r.deleted_at IS NULL
		JOIN role_permissions rp ON rp.tenant_id = r.tenant_id AND rp.role_id = r.id
		WHERE d.grantee_id = $1 AND d.revoked_at IS NULL AND d.starts_at <= now() AND d.ends_at > now()`, func(r pgx.Rows) error {
		var l lent
		if err := r.Scan(&l.grantor, &l.pattern, &l.scope, &l.ends); err != nil {
			return err
		}
		all = append(all, l)
		return nil
	}, userID); err != nil || len(all) == 0 {
		return err
	}
	a.Base = Compute(*in)
	grantors := map[string]Effective{}
	for _, l := range all {
		eff, ok := grantors[l.grantor]
		if !ok {
			gin := Inputs{Catalog: in.Catalog, EnabledModules: in.EnabledModules}
			if err := loadPrincipal(ctx, tx, l.grantor, &gin, nil); err != nil {
				return err
			}
			eff = Compute(gin)
			grantors[l.grantor] = eff
		}
		if !eff.CanGrantPattern(in.Catalog, l.pattern, l.scope) {
			continue
		}
		in.Grants = append(in.Grants, Grant{l.pattern, l.scope})
		if !a.Delegated || l.ends.Before(a.DelegatedUntil) {
			a.DelegatedUntil = l.ends
		}
		a.Delegated = true
	}
	return nil
}
