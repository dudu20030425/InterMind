-- Offline migration for MySQL 8. Back up and stop interview writes first.
-- Inspect SHOW CREATE TABLE interview_dialogues and information_schema first.
-- Run each ADD only if that column/index is absent; do not re-run blindly.
-- Existing dialogues retain NULL indexes: never guess historical question numbers.
ALTER TABLE interview_dialogues ADD COLUMN question_index INT NULL;
ALTER TABLE interview_dialogues ADD UNIQUE KEY uq_dialogue_question (report_id, question_index);
-- Only for old init.sql installations containing these legacy columns:
ALTER TABLE interview_dialogues MODIFY topic_id BIGINT UNSIGNED NOT NULL DEFAULT 0;
ALTER TABLE interview_dialogues MODIFY parent_id BIGINT UNSIGNED NOT NULL DEFAULT 0;
-- Verify before deploying the application:
SHOW CREATE TABLE interview_dialogues;
SHOW CREATE TABLE interview_record;
SELECT report_id, question_index, COUNT(*) FROM interview_dialogues
WHERE question_index IS NOT NULL GROUP BY report_id, question_index HAVING COUNT(*) > 1;
-- Rollback application first. Retain question_index data for recovery; dropping
-- its index/column removes idempotency and must be a separately reviewed action.
