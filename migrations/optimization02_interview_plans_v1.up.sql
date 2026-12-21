-- Explicit MySQL 8/InnoDB migration for Stage4.2. AutoMigrate must not run it.
-- MySQL DDL auto-commits; this file is not a transactional migration.

CREATE TABLE opt2_interview_plans (
  plan_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  report_id BIGINT UNSIGNED NOT NULL,
  session_id VARBINARY(128) NOT NULL,
  project_id BIGINT UNSIGNED NOT NULL,
  project_version_id BIGINT UNSIGNED NOT NULL,
  topic_profile VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  topics_hash BINARY(32) NOT NULL,
  plan_profile VARCHAR(128) NOT NULL,
  revision BIGINT UNSIGNED NOT NULL,
  plan_hash BINARY(32) NOT NULL,
  plan_json JSON NOT NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  PRIMARY KEY (plan_id),
  UNIQUE KEY uq_interview_plan_scope (user_id, session_id, report_id),
  UNIQUE KEY uq_interview_plan_report (report_id),
  KEY idx_interview_plan_project (user_id, project_id, project_version_id),
  CONSTRAINT fk_interview_plan_session
    FOREIGN KEY (user_id, session_id, report_id)
    REFERENCES interview_state_sessions (user_id, session_id, report_id)
    ON DELETE RESTRICT,
  CONSTRAINT fk_interview_plan_version
    FOREIGN KEY (project_id, project_version_id)
    REFERENCES opt2_project_versions (project_id, version_id)
    ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
