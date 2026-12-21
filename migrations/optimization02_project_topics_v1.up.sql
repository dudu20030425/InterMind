-- Explicit MySQL 8/InnoDB migration for Stage4.1. AutoMigrate must not run it.
-- A generated topic collection is visible only after this table and the
-- TopicGenerations marker in opt2_project_versions.counts commit together.

CREATE TABLE opt2_project_topics (
  topic_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  project_id BIGINT UNSIGNED NOT NULL,
  version_id BIGINT UNSIGNED NOT NULL,
  topic_profile VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  name VARCHAR(255) NOT NULL,
  aliases JSON NOT NULL,
  business_scenario TEXT NOT NULL,
  mechanisms JSON NOT NULL,
  technical_tags JSON NOT NULL,
  competencies JSON NOT NULL,
  question_intents JSON NOT NULL,
  cognitive_depths JSON NOT NULL,
  importance VARCHAR(16) NOT NULL,
  source_status VARCHAR(16) NOT NULL,
  evidence_refs JSON NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (project_id, version_id, topic_profile, topic_id),
  KEY idx_topic_profile (version_id, topic_profile),
  CONSTRAINT fk_topic_version FOREIGN KEY (project_id, version_id)
    REFERENCES opt2_project_versions (project_id, version_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
