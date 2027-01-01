-- SAD-07: the platform tier may read the sensitive-read log across institutes (audit_log already has such a policy).
-- Read only: writes stay with the institute policy, and the table remains append-only.
CREATE POLICY data_access_log_platform_read ON data_access_log FOR SELECT USING (app_is_platform());
-- Keyset pagination across institutes.
CREATE INDEX data_access_log_time_idx ON data_access_log (occurred_at DESC, id DESC);
CREATE INDEX audit_log_time_idx ON audit_log (occurred_at DESC, id DESC);
