# 0003. Sign-in over an existing session and request limits

Status: accepted (delegated), 2026-12-01.

## Sign-in

A sign-in request that carries a session cookie is accepted from the configured origin. When the new sign-in succeeds, the previous session is revoked. A failed sign-in leaves it untouched. Origin checking still prevents another site from signing a browser in.

## Failed passwords

Five failures from one client address block that address for the account for five minutes. Fifty failures within the hour, from any addresses, block the account for five minutes. A single client therefore cannot lock the owner out, while distributed guessing is still slowed. Someone controlling ten addresses can still block an account temporarily. Counters store a hash of the address.

## Request limits

Limits are token buckets held in memory by each server process. Sign-in and MFA attempts are also counted per minute in the database, so that replicas share that budget; only a hash of the address is stored, for at most a few minutes, and an attempt that cannot be counted is refused. The other limits apply to each instance. Refusals return 429 with `Retry-After`.

| Limit | Default | Burst |
|---|---|---|
| Ingestion, per collection key | 50 requests/s | 100 |
| Ingestion, rejected credentials per address | 1/s | 30 |
| Management, per address | 20 requests/s | 100 |
| Sign-in and MFA, per address | 10/min | 10 |

Forwarded-address headers are ignored except from the proxies configured with `argos-server -trusted-proxies`.
