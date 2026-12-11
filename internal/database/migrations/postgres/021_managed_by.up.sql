-- Configuration as code (issue #198). An org, project or access group created
-- or adopted through the management API names what manages it, e.g.
-- 'terraform'. The web UI shows that and keeps its settings read-only, so a
-- change made there cannot be silently undone by the next apply.
--
-- NULL means managed in Asiakirjat itself, so existing rows change nothing.
ALTER TABLE orgs ADD COLUMN managed_by VARCHAR(64) NULL;
ALTER TABLE projects ADD COLUMN managed_by VARCHAR(64) NULL;
ALTER TABLE access_groups ADD COLUMN managed_by VARCHAR(64) NULL;
