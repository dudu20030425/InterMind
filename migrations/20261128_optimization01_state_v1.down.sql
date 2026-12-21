-- Destructive explicit rollback: disable feature and export/backup new data first.
-- Prefer application rollback with tables retained. Never touch legacy tables/indexes.
DROP TABLE `interview_state_events`;
ALTER TABLE `interview_question_publications`
  DROP FOREIGN KEY `fk_publication_source`,
  DROP FOREIGN KEY `fk_publication_canonical`,
  DROP FOREIGN KEY `fk_publication_terminal`;
DROP TABLE `interview_assessment_runs`;
DROP TABLE `interview_question_publications`;
DROP TABLE `interview_state_sessions`;

