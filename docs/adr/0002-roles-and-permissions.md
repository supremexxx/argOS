# 0002. Project roles and permissions

Status: accepted (delegated), 2026-12-01.

## Context

Authorization checks explicit project grants against a role policy. Nothing assigned roles beyond the first owner.

## Decision

A member holds at most one role per project. Assigning a role grants exactly these permissions:

| Role | events.read, issues.read | issues.triage | jobs.cancel, jobs.replay | events.export |
|---|---|---|---|---|
| viewer | yes | | | |
| developer | yes | yes | | |
| project_admin | yes | yes | yes | |
| organization_owner | yes | yes | yes | yes |

Export stays with owners, as the design gives viewers no export by default and reserves sensitive operations for reauthenticated owners. Changing or removing a role revokes the member's tokens and sessions for that project. The last owner of a project cannot be removed or demoted. Administrative roles require MFA.

## Consequences

Grant rows are append-only history: a role can be granted again after revocation (schema version 17).
