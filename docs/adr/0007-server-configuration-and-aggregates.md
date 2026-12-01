# 0007 Server, configuration, normalization and aggregates

Status: accepted (delegated), 2026-12-01.

## Decisions

- `argos-server` runs gateway, management, processing and retention in one process on separate listeners. The separate commands stay for split deployments.
- Settings resolve flag, then environment, then file, then default, and are all validated before the database is opened. The file is JSON, versioned, strict, and cannot hold secrets.
- Internal metrics are served in Prometheus text on a loopback listener, disabled by default.
- Forwarded client addresses are believed only from configured proxies; a rule trusting every address is refused.
- Normalization is a versioned mapping from filtered events to measurements. It does not change grouping signatures, so no incident moves.
- Aggregates are written in the job's transaction at minute, hour and day resolution, with the durations proposed by the design (7, 30, 180 and 730 days). Distributions are power-of-two bins, coarse but mergeable.
- Each project has at most 2,000 series.

## Not covered

No query API for aggregates, no finer percentile sketch, no recomputation after event deletion. Rate limits are not shared between replicas.
