DELETE FROM role_template_permissions WHERE permission_code IN ('iam.access_review.decide', 'iam.login_network.view');
DELETE FROM role_permissions WHERE permission_code IN ('iam.access_review.decide', 'iam.login_network.view');
DELETE FROM user_permission_overrides WHERE permission_code IN ('iam.access_review.decide', 'iam.login_network.view');
DELETE FROM permissions WHERE code IN ('iam.access_review.decide', 'iam.login_network.view');
DROP TABLE IF EXISTS access_review_decisions;
DROP TABLE IF EXISTS sign_in_events;
