-- Destructive explicit development rollback only; never run automatically.
-- MySQL DDL auto-commits. Remove only the topic marker namespace before the
-- table drop; an interrupted down migration can still be retried safely.
UPDATE opt2_project_versions
SET counts = JSON_REMOVE(counts, '$.TopicGenerations')
WHERE counts IS NOT NULL
  AND JSON_CONTAINS_PATH(counts, 'one', '$.TopicGenerations') = 1;

DROP TABLE opt2_project_topics;
