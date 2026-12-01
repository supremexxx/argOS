-- Revoked grants stay as history, so that a permission can be granted again.
DROP TRIGGER grant_revoke_only;
DROP TRIGGER grant_no_delete;
CREATE TABLE grants_history (
  org_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  role_id TEXT NOT NULL,
  permission TEXT NOT NULL CHECK (length(CAST(permission AS BLOB)) BETWEEN 1 AND 256),
  revoked_audit_id TEXT,
  grant_id INTEGER PRIMARY KEY,
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, role_id) REFERENCES roles (org_id, role_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, revoked_audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
) STRICT;
INSERT INTO grants_history(org_id,project_id,user_id,role_id,permission,revoked_audit_id) SELECT org_id,project_id,user_id,role_id,permission,revoked_audit_id FROM grants;
DROP TABLE grants;
ALTER TABLE grants_history RENAME TO grants;
CREATE UNIQUE INDEX grants_active ON grants (project_id, user_id, role_id, permission) WHERE revoked_audit_id IS NULL;
CREATE INDEX grants_member ON grants (project_id, user_id);
CREATE TRIGGER grant_revoke_only BEFORE UPDATE ON grants WHEN (OLD.revoked_audit_id IS NOT NULL OR NEW.revoked_audit_id IS NULL OR OLD.org_id<>NEW.org_id OR OLD.project_id<>NEW.project_id OR OLD.user_id<>NEW.user_id OR OLD.role_id<>NEW.role_id OR OLD.permission<>NEW.permission OR OLD.grant_id<>NEW.grant_id) BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER grant_no_delete BEFORE DELETE ON grants BEGIN SELECT RAISE(ABORT,'immutable record'); END;
