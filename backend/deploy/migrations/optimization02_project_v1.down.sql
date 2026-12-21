-- DESTRUCTIVE explicit development rollback only; never automatic production rollback.
-- MySQL DDL auto-commits.
DROP TABLE opt2_import_jobs;
DROP TABLE opt2_chunks;
DROP TABLE opt2_occurrences;
DROP TABLE opt2_symbols;
DROP TABLE opt2_project_files;
DROP TABLE opt2_project_versions;
DROP TABLE opt2_projects;
