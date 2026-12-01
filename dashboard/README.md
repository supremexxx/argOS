# argOS dashboard (draft)

React and TypeScript interface served by `argos-management` on its own origin.

```bash
cd dashboard && npm ci --ignore-scripts && npm test && npm run build
```

Then start the server with the built files, the browser origin and the MFA key:

```bash
ARGOS_MFA_KEY=... ARGOS_MANAGEMENT_ORIGIN=https://argos.example.test:8443 go run ./cmd/argos-management -engine sqlite3 -sqlite-path /absolute/path/argos.db -tls-cert /path/cert.pem -tls-key /path/key.pem -dashboard /absolute/path/dashboard/dist
```

Run the Go command from `core/`. The origin must be exactly the address opened in the browser.

## What it does

Sign-in with login, password, project ID and MFA code; incident list filtered by status; latest event with stack, causes and breadcrumbs; status changes; sign-out. Values redacted by the privacy filter appear as `[redacted]`.

## Limits

- The project ID is typed once: the browser then offers the last ten that signed in, kept in local storage. No route lists the projects of a user, because a session belongs to one project from sign-in.
- MFA proof lasts five minutes. The page then offers to enter a new code.
- The session is remembered by the browser tab. While it is open, signing in from another tab is refused until sign-out or expiry (30 minutes idle).
- Incident titles are the filtered error type or crash category, so unlisted values show as `[redacted]`. The list has no search, charts or live updates.
- English only. Accessibility has not been audited and no browser matrix is verified.
