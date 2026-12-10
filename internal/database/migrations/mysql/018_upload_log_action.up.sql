-- The upload log also records deletions (issue #178): 'upload' for an upload
-- or re-upload (is_reupload tells them apart), 'delete' for a version an
-- editor removed, 'expire' for one retention removed.
ALTER TABLE upload_logs ADD COLUMN action VARCHAR(16) NOT NULL DEFAULT 'upload';
