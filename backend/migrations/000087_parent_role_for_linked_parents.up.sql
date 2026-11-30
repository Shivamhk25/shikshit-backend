-- Parent role for linked parent accounts (founder A-35). From now on linking an account to a guardian gives it the
-- institute's Parent role (user_roles.reason = 'parent_link'), so a school can turn parent self-service off per
-- role. This gives the role to every live account already linked to a guardian, in every institute that has a live
-- role with code 'parent', unless the account already has a grant of that role (by hand or otherwise): those are left
-- as they are. granted_by is NULL: the migration, not a person, made the grant.
-- Runs as the owner, which row-level security does not restrict (like 000012 and 000062); the composite tenant
-- foreign keys still hold because tenant_id comes from the user and the role of the same institute. Idempotent. The
-- user_roles trigger bumps each account's access version, so signed-in parents pick the role up.
INSERT INTO user_roles (tenant_id, user_id, role_id, granted_by, reason)
SELECT u.tenant_id, u.id, r.id, NULL, 'parent_link'
FROM users u
JOIN roles r ON r.tenant_id = u.tenant_id AND r.code = 'parent' AND r.deleted_at IS NULL
WHERE u.person_type = 'guardian' AND u.person_id IS NOT NULL AND u.deleted_at IS NULL
ON CONFLICT (user_id, role_id) DO NOTHING;
