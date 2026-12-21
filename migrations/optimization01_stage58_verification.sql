-- Explicit deployment only. This file is not executed by the application.
CREATE TABLE IF NOT EXISTS interview_verification_details (
 run_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
 user_id BIGINT UNSIGNED NOT NULL,
 report_id BIGINT UNSIGNED NOT NULL,
 session_id VARCHAR(128) NOT NULL,
 attempt_id VARCHAR(128) NOT NULL,
 schema_version VARCHAR(64) NOT NULL,
 payload_json JSON NOT NULL,
 content_hash CHAR(64) NOT NULL,
 INDEX idx_verification_owner (user_id, report_id, session_id),
 CONSTRAINT fk_verification_run FOREIGN KEY (run_id) REFERENCES interview_assessment_runs(id)
) ENGINE=InnoDB;
