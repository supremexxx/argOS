-- Revoked grants stay as history, so that a permission can be granted again.
ALTER TABLE grants DROP CONSTRAINT grants_pkey;
ALTER TABLE grants ADD COLUMN grant_id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY;
CREATE UNIQUE INDEX grants_active ON grants (project_id, user_id, role_id, permission) WHERE revoked_audit_id IS NULL;
CREATE INDEX grants_member ON grants (project_id, user_id);
