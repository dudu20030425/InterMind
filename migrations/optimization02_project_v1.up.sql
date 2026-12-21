-- Explicit MySQL 8/InnoDB migration; application AutoMigrate must not run this.
-- DATETIME values are UTC. DDL auto-commits: no single migration transaction.
-- No user FK: preserve legacy user deletion semantics; trusted auth supplies owner.
-- active_version same-project/READY enforcement belongs to later publication transaction.

CREATE TABLE opt2_projects (
  project_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  owner_id BIGINT UNSIGNED NOT NULL,
  name VARCHAR(255) NOT NULL,
  creation_request_key VARBINARY(128) NULL,
  active_version_id BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (project_id),
  UNIQUE KEY uq_project_creation (owner_id, creation_request_key),
  UNIQUE KEY uq_project_owner (owner_id, project_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE opt2_project_versions (
  version_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  project_id BIGINT UNSIGNED NOT NULL,
  version_no BIGINT UNSIGNED NOT NULL,
  manifest_hash BINARY(32) NULL,
  external_model_consent TINYINT(1) NOT NULL DEFAULT 0,
  filter_profile VARCHAR(255) NULL,
  parser_profile VARCHAR(255) NULL,
  splitter_profile VARCHAR(255) NULL,
  embedding_profile VARCHAR(255) NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'PENDING',
  counts JSON NULL,
  diagnostics JSON NULL,
  created_at DATETIME(3) NOT NULL,
  ready_at DATETIME(3) NULL,
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (version_id),
  UNIQUE KEY uq_version_no (project_id, version_no),
  UNIQUE KEY uq_version_project (project_id, version_id),
  KEY idx_version_status (project_id, status),
  CONSTRAINT fk_version_project FOREIGN KEY (project_id) REFERENCES opt2_projects (project_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE opt2_project_files (
  file_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  version_id BIGINT UNSIGNED NOT NULL,
  path VARBINARY(512) NOT NULL,
  path_hash BINARY(32) NOT NULL,
  language VARCHAR(32) NOT NULL,
  byte_size BIGINT UNSIGNED NOT NULL,
  content_hash BINARY(32) NULL,
  raw_content MEDIUMBLOB NULL,
  disposition VARCHAR(16) NOT NULL,
  exclusion_reason VARCHAR(255) NULL,
  parse_status VARCHAR(16) NOT NULL,
  PRIMARY KEY (file_id),
  UNIQUE KEY uq_file_path (version_id, path_hash),
  UNIQUE KEY uq_file_version (version_id, file_id),
  CONSTRAINT fk_file_version FOREIGN KEY (version_id) REFERENCES opt2_project_versions (version_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE opt2_symbols (
  symbol_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  version_id BIGINT UNSIGNED NOT NULL,
  file_id BIGINT UNSIGNED NOT NULL,
  kind VARCHAR(32) NOT NULL,
  short_name VARCHAR(255) NOT NULL,
  qualified_name TEXT NOT NULL,
  signature TEXT NOT NULL,
  receiver TEXT NOT NULL,
  parent_symbol_id BIGINT UNSIGNED NULL,
  start_byte BIGINT UNSIGNED NOT NULL,
  end_byte BIGINT UNSIGNED NOT NULL,
  qualified_name_hash BINARY(32) NOT NULL,
  PRIMARY KEY (symbol_id),
  UNIQUE KEY uq_symbol_identity (version_id, file_id, start_byte, end_byte, kind),
  UNIQUE KEY uq_symbol_version (version_id, symbol_id),
  KEY idx_symbol_qualified (version_id, qualified_name_hash),
  KEY idx_symbol_short (version_id, short_name),
  KEY idx_symbol_parent (version_id, parent_symbol_id),
  CONSTRAINT fk_symbol_file FOREIGN KEY (version_id, file_id) REFERENCES opt2_project_files (version_id, file_id),
  CONSTRAINT fk_symbol_parent FOREIGN KEY (version_id, parent_symbol_id) REFERENCES opt2_symbols (version_id, symbol_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE opt2_occurrences (
  occurrence_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  version_id BIGINT UNSIGNED NOT NULL,
  file_id BIGINT UNSIGNED NOT NULL,
  source_symbol_id BIGINT UNSIGNED NULL,
  target_symbol_id BIGINT UNSIGNED NULL,
  target_text TEXT NOT NULL,
  kind VARCHAR(32) NOT NULL,
  start_byte BIGINT UNSIGNED NOT NULL,
  end_byte BIGINT UNSIGNED NOT NULL,
  resolution VARCHAR(16) NOT NULL,
  PRIMARY KEY (occurrence_id),
  KEY idx_occurrence_target (version_id, target_symbol_id),
  KEY idx_occurrence_source (version_id, source_symbol_id),
  KEY idx_occurrence_file (version_id, file_id),
  CONSTRAINT fk_occurrence_file FOREIGN KEY (version_id, file_id) REFERENCES opt2_project_files (version_id, file_id),
  CONSTRAINT fk_occurrence_source FOREIGN KEY (version_id, source_symbol_id) REFERENCES opt2_symbols (version_id, symbol_id),
  CONSTRAINT fk_occurrence_target FOREIGN KEY (version_id, target_symbol_id) REFERENCES opt2_symbols (version_id, symbol_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE opt2_chunks (
  chunk_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  version_id BIGINT UNSIGNED NOT NULL,
  file_id BIGINT UNSIGNED NOT NULL,
  parent_symbol_id BIGINT UNSIGNED NULL,
  ordinal BIGINT UNSIGNED NOT NULL,
  start_byte BIGINT UNSIGNED NOT NULL,
  end_byte BIGINT UNSIGNED NOT NULL,
  content_hash BINARY(32) NOT NULL,
  splitter_version VARCHAR(255) NOT NULL,
  indexable TINYINT(1) NOT NULL,
  embedding_input_hash BINARY(32) NULL,
  index_state VARCHAR(16) NOT NULL,
  PRIMARY KEY (chunk_id),
  UNIQUE KEY uq_chunk_ordinal (version_id, file_id, ordinal),
  KEY idx_chunk_parent (version_id, parent_symbol_id),
  CONSTRAINT fk_chunk_file FOREIGN KEY (version_id, file_id) REFERENCES opt2_project_files (version_id, file_id),
  CONSTRAINT fk_chunk_parent FOREIGN KEY (version_id, parent_symbol_id) REFERENCES opt2_symbols (version_id, symbol_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE opt2_import_jobs (
  job_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  version_id BIGINT UNSIGNED NOT NULL,
  project_id BIGINT UNSIGNED NOT NULL,
  owner_id BIGINT UNSIGNED NOT NULL,
  request_key VARBINARY(128) NULL,
  request_fingerprint BINARY(32) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'PENDING',
  phase VARCHAR(32) NOT NULL,
  attempts INT UNSIGNED NOT NULL DEFAULT 0,
  next_run_at DATETIME(3) NULL,
  lease_token VARBINARY(128) NULL,
  lease_until DATETIME(3) NULL,
  last_error TEXT NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  PRIMARY KEY (job_id),
  UNIQUE KEY uq_job_version (version_id),
  UNIQUE KEY uq_job_request (owner_id, project_id, request_key),
  KEY idx_job_next (status, next_run_at),
  KEY idx_job_lease (status, lease_until),
  KEY idx_job_project_version (project_id, version_id),
  CONSTRAINT fk_job_version FOREIGN KEY (project_id, version_id) REFERENCES opt2_project_versions (project_id, version_id),
  CONSTRAINT fk_job_owner FOREIGN KEY (owner_id, project_id) REFERENCES opt2_projects (owner_id, project_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

