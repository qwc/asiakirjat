-- Per-project regular expression naming the versions that may never be
-- overwritten (issue #158). The first upload of a matching tag is accepted;
-- a re-upload is refused.
--
-- NULL falls back to projects.immutable_pattern in the config, which is
-- empty by default, so existing projects are unaffected.
ALTER TABLE projects ADD COLUMN version_immutable_pattern TEXT NULL;
