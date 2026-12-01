# 0004 Credentials, secrets, audit and deletion

Status: accepted (delegated), 2026-12-01.

## Decisions

- Rotation creates a new credential with the same project, environment or permissions. The replaced one expires after an overlap (24 hours by default, in the commands and the API; at most 30 days) and is never extended. A rotated token keeps only the permissions its owner still holds.
- Secrets can be read from files (`NAME_FILE`), so that a deployment can mount them instead of putting them in the environment. Setting both forms is an error.
- Changing the MFA key re-encrypts all TOTP secrets in one transaction. A wrong current key changes nothing.
- The cursor key can be replaced while `ARGOS_CURSOR_KEY_PREVIOUS` holds the old one: new cursors use the new key and old ones stay readable until the variable is removed.
- A refused password or second factor of a known user is audited in each of their organizations. Attempts on unknown logins are not stored, so that the audit table cannot be filled with arbitrary names.
- Audit reading, export and deletion are local commands. They require database access, like the rest of administration.
- Export writes the filtered events as stored. Its audit entry is committed before data is read, so an interrupted export stays visible.
- Deleting one event keeps its receipt, so that a client retry cannot restore it. Purging a project requires its slug and keeps configuration, members, keys and audit.

## Not covered

Backups keep deleted data until they expire. Deletion by end-user identifier needs normalized identifiers and is not offered. The database may keep deleted pages on disk until it reuses or vacuums them.
