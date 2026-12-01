# 0005 First owner, recovery codes and passkeys

Status: accepted (delegated), 2026-12-01.

## Decisions

- The first owner can be created from a browser with a token that only a local operator can issue. It is single-use, expires within 24 hours (1 hour by default), exists only while the instance is empty, and the whole creation is one transaction. The owner starts with a password, TOTP and recovery codes.
- Recovery codes are ten random 80-bit values, stored hashed, usable once. They share the TOTP failure counter and block. A factor reset removes them.
- WebAuthn is implemented with `github.com/go-webauthn/webauthn` rather than by hand. Passkeys are discoverable, require user verification, and no attestation is checked.
- A passkey sign-in is passwordless and counts as multi-factor proof for five minutes, like TOTP.
- A passkey belongs to one membership. It cannot open a session in another organization.
- Registering one needs the password again, and a TOTP or recovery code when the member has an administrative role or an enrolled factor. An administrator without a factor cannot register. A passkey registered with only a password stops working if its owner later becomes an administrator.
- A signature counter that goes backwards refuses the sign-in and is audited.
- Challenges are stored hashed, expire after five minutes and work once. Their number is bounded; a new one replaces the oldest, and starting a sign-in counts against the sign-in rate limit.
- Recovery ends earlier access: a password change revokes every passkey of the user, a factor reset revokes the passkeys and browser sessions of that membership, and removing a member from the organization's last project revokes their passkeys there.

## Not covered

No attestation or authenticator allow-list. Renewing proof inside a session uses TOTP or a recovery code; a member with only a passkey signs in again. No self-service passkey removal or dashboard screen.
