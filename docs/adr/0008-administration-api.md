# 0008 Administration through the management API

Status: accepted (delegated), 2026-12-01.

## Decisions

- Members, environments, collection keys, projects and the audit can be administered over the API, from a browser session only. Management tokens keep telemetry permissions and cannot administer.
- Every operation needs a second factor proven within five minutes and is evaluated by the role policy inside the transaction that makes the change, so a revocation cannot race with it.
- Owners manage members; owners and project administrators manage environments and collection keys; owners create projects and read the audit.
- Organization operations are available to a member holding the organization owner role on the project they signed in to. Giving that role to someone gives them those rights.
- Operations apply to the project of the session. Another project needs a sign-in to it.

## Not covered

No invitation or self-service password setup: a new member's password and TOTP factor are still set by local commands. Passkeys, tokens and organizations are administered locally. No dashboard screens.
