DROP INDEX IF EXISTS audit_log_time_idx;
DROP INDEX IF EXISTS data_access_log_time_idx;
DROP POLICY IF EXISTS data_access_log_platform_read ON data_access_log;
