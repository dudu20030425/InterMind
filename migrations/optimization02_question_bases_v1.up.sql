-- Explicit MySQL 8/InnoDB migration for Stage4.4. AutoMigrate must not run it.
-- This table stores internal draft generation bases, not published questions.

CREATE TABLE opt2_question_bases (
  basis_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  report_id BIGINT UNSIGNED NOT NULL,
  session_id VARBINARY(128) NOT NULL,
  question_index INT NOT NULL,
  profile VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  basis_status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  question_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  project_id BIGINT UNSIGNED NOT NULL,
  project_version_id BIGINT UNSIGNED NOT NULL,
  snapshot_build_id BINARY(32) NOT NULL,
  snapshot_manifest_hash BINARY(32) NOT NULL,
  topic_plan_revision BIGINT UNSIGNED NOT NULL,
  topic_plan_hash BINARY(32) NOT NULL,
  strategy VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  source_intent VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  source_status VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  source_mode VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  fallback_reason VARCHAR(256) NOT NULL,
  fallback_candidate VARCHAR(256) NOT NULL,
  basis_hash BINARY(32) NOT NULL,
  basis_json JSON NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (basis_id),
  UNIQUE KEY uq_question_basis_question (session_id, question_index),
  KEY idx_question_basis_project (user_id, project_id, project_version_id),
  KEY idx_question_basis_plan (user_id, session_id, report_id, topic_plan_revision),
  CONSTRAINT fk_question_basis_session
    FOREIGN KEY (user_id, session_id, report_id)
    REFERENCES interview_state_sessions (user_id, session_id, report_id)
    ON DELETE RESTRICT,
  CONSTRAINT fk_question_basis_version
    FOREIGN KEY (project_id, project_version_id)
    REFERENCES opt2_project_versions (project_id, version_id)
    ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
