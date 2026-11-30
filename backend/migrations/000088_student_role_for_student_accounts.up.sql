-- Student role for student accounts (founder A-35). From now on linking an account to a student (users.person_type =
-- 'student', through the Users screen) gives it the institute's Student role (user_roles.reason = 'student_link'), so
-- a school can turn student self-service off per role. This gives the role to every live account already linked to
-- a student, in every institute that has a live role with code 'student', unless the account already has a grant of
-- that role (by hand or otherwise): those are left as they are. granted_by is NULL: the migration, not a person, made
-- the grant.
-- Runs as the owner, which row-level security does not restrict (like 000087); the composite tenant foreign keys still
-- hold because tenant_id comes from the user and the role of the same institute. Idempotent. The user_roles trigger
-- bumps each account's access version, so signed-in students pick the role up.
INSERT INTO user_roles (tenant_id, user_id, role_id, granted_by, reason)
SELECT u.tenant_id, u.id, r.id, NULL, 'student_link'
FROM users u
JOIN roles r ON r.tenant_id = u.tenant_id AND r.code = 'student' AND r.deleted_at IS NULL
WHERE u.person_type = 'student' AND u.person_id IS NOT NULL AND u.deleted_at IS NULL
ON CONFLICT (user_id, role_id) DO NOTHING;
