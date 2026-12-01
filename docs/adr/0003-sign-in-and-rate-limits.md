# 0003. Sign-in over an existing session and request limits

Status: accepted (delegated), 2026-12-01.

## Sign-in

A sign-in request that carries a session cookie is accepted from the configured origin. When the new sign-in succeeds, the previous session is revoked. A failed sign-in leaves it untouched. Origin checking still prevents another site from signing a browser in.

## Request limits

Limits are token buckets held in memory by each server process; they protect one instance and are not shared between replicas. Refusals return 429 with `Retry-After`.

| Limit | Default | Burst |
|---|---|---|
| Ingestion, per collection key | 50 requests/s | 100 |
| Ingestion, rejected credentials per address | 1/s | 30 |
| Management, per address | 20 requests/s | 100 |
| Sign-in and MFA, per address | 10/min | 10 |

Forwarded-address headers are ignored until trusted proxies can be configured.
