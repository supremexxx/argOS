-- The environment is server-selected and belongs to the credential's project.
CREATE UNIQUE INDEX collection_credential_project ON credentials (org_id, credential_id, project_id);
CREATE TABLE collection_key_scopes (
  org_id TEXT NOT NULL,
  credential_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  PRIMARY KEY (org_id, credential_id),
  FOREIGN KEY (org_id, credential_id, project_id) REFERENCES credentials (org_id, credential_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, environment_id) REFERENCES environments (project_id, environment_id) ON DELETE RESTRICT
) STRICT;
-- Keep scope with the receipt after raw events expire.
ALTER TABLE event_dedup ADD COLUMN environment_id TEXT;
