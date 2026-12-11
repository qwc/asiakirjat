-- Retention defaults per organization (issue #160). A project without its
-- own retention period or keep pattern takes its organization's, and only
-- then the instance default from the config.
--
-- NULL inherits, so existing organizations change nothing.
ALTER TABLE orgs ADD COLUMN retention_days INTEGER NULL;
ALTER TABLE orgs ADD COLUMN version_keep_pattern TEXT NULL;
