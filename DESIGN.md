# DESIGN

## Data model and API

Three tables (SQLite, migrations embedded and applied at start-up in a transaction each, tracked in `schema_migrations`):

* `sites(id, name UNIQUE, timezone, created_at)`
* `devices(id, site_id → sites, name, type, UNIQUE(site_id,name))`
* `config_versions(device_id → devices, version, config, author, message, rollback_of, created_at)`, **primary key `(device_id, version)`**.

Config history is its own append-only table rather than a "current config" column plus an audit log: the current config *is* the row with the highest version, so there is no second copy to drift. A trigger rejects `UPDATE` on it. Deleting a device cascades to its history; deleting a site that still has devices is refused (409).

REST, JSON, errors shaped `{"error":{"code","message","fields":[{field,message}]}}`:

| Route | Notes |
|---|---|
| `GET/POST /api/sites`, `GET/PUT/DELETE /api/sites/{id}` | 201/200/204, 422 on validation, 409 duplicate / in use |
| `GET/POST /api/sites/{id}/devices`, `GET/PUT/DELETE /api/devices/{id}` | creating a device also creates **version 1** (default or supplied config) so every device always has a current config |
| `GET /api/devices/{id}/config` | **agent read path**: body is the bare config, `ETag: "<version>"`, `If-None-Match` → 304, optional `?wait=N` long poll |
| `PUT /api/devices/{id}/config` | `{base_version, config, message}`; `If-Match` accepted instead |
| `GET /api/devices/{id}/versions?limit&before` | newest first; keyset pagination on version (`next_before`) |
| `POST /api/devices/{id}/rollback` | `{to_version, base_version, message}` |

The ETag is simply the version number: versions are immutable and monotonic, so it is a perfect validator and a 304 costs one indexed `MAX(version)` query. `GET /api/devices/{id}` (used by the UI) returns the device plus its current version, so the token-protected agent path is not needed by humans.

Assumptions: author comes from `X-User` (required on every write, 1–100 chars); extra config keys are rejected (a typo should not silently become "applied"); `upload_bandwidth_kbps` is 1–100000; agents are addressed by device id (derived from the StatefulSet ordinal).

## Preventing lost updates; rollback

Every write states the version it was based on (`If-Match` or `base_version`; absent → 428, so there is no "blind" write). In one transaction the store reads the latest version, compares, and inserts `latest+1`; a mismatch returns **409 with the current version object** so the UI can diff. Two layers protect it: the pool has one connection (writes are serialised), and the `(device_id, version)` primary key makes a racing insert fail rather than overwrite. A test fires 10 concurrent writers on the same base; exactly one wins.

Rollback copies the old version's content into a **new** version (`rollback_of` records the source). History is never edited. Rollback re-validates the old content against *today's* rules and refuses (422) if it would no longer pass, and it takes `base_version` too, so rolling back "blind" over someone's newer change conflicts like any other write.

## Agent behaviour on a bad network

* **Conditional GET** with the last seen ETag; unchanged config → 304, a few hundred bytes.
* **Long poll** (`?wait=25`): the server holds the request until the version changes, so changes land in about a second; if the server ignores `wait` (or long polling is off) the agent falls back to polling every `POLL_INTERVAL`, and a minimum gap prevents hot loops either way.
* **Failure**: exponential backoff 1s → 60s with equal jitter (half fixed, half random) so a fleet does not stampede a recovering API. The last good config stays in memory and on disk; liveness never depends on the API.
* **Durability**: applied config is written to `applied.json` atomically (temp file, fsync, rename) on a PVC. On start the agent loads it *before* any network call, re-validating it. If the write fails, the version is not marked as seen, so it retries.
* **Validation**: the agent runs the same `validate` package as the API and never applies a config that fails; the rejected ETag is remembered so it is not re-downloaded each poll.
* SIGTERM cancels the context; in-flight requests abort and the process exits 0.

## Deployment choices

Kustomize (plain YAML plus one `kustomization.yaml`): no templating engine to install, one `kubectl apply -k`, enough for one environment. SQLite on a `local-path` PVC owned by the API pod, instead of a separate Postgres, because there is a single writer, no credentials to manage, and fewer moving parts to demo and break; the trade-off is a single API replica and `Recreate` rollouts. Agents are a **StatefulSet** so each replica has a stable identity (→ device id) and its own PVC. Images are `FROM scratch`, static, non-root (65532), read-only root FS, all capabilities dropped. A Secret holds the agent bearer token (a clearly marked local default). Probes and requests/limits on every container.

## Stretch goals chosen, and why

1. **Push updates (long poll).** The brief's core problem is slow, unreliable links; long polling is plain HTTP, passes Traefik and proxies unchanged, and degrades to normal polling. Fits the existing ETag design with ~40 lines.
2. **Security hardening.** Cheap, declarative and reviewable: default-deny NetworkPolicy with explicit allows (Traefik → API/UI, agents → API), per-workload ServiceAccounts with no token mounted, read-only root FS, no privilege escalation, dropped capabilities, seccomp `RuntimeDefault`.

Not done: metrics, CI, staged rollout, audit search UI, gRPC, zero-downtime deploys (incompatible with `Recreate` + SQLite).

## 10,000 sites

Roughly 30–50k devices. Reads dominate and are 304s, so: move to **PostgreSQL**, run many stateless API replicas behind the Service, and use `LISTEN/NOTIFY` (or a small broker) in place of the in-process hub so any replica can wake any waiter; a cache or CDN in front of `GET /config` keyed by ETag would absorb most polls. Keep jitter on every client timer; add per-device credentials (mTLS or tokens) instead of one shared secret; paginate and index the device list and add search; partition or archive old versions; add staged rollout (per site / percentage, with automatic halt on agent-reported failure) and agent-reported applied version + metrics and alerts (devices behind by N versions, 5xx rate, p99 latency, agents not seen for X minutes). Operators would need RBAC, audit search, and per-site permissions.

## Deliberately left out

Operator authentication/authorisation, per-device identity, metrics, staged rollout, multi-replica API, UI for site/device CRUD, schema evolution of the config (versioned schema), and any verification beyond the tests in this repo (see README).

## AI tools

Claude (Anthropic) wrote the first draft of all code, manifests and docs in one session from the brief. I did not have a Go toolchain there, so **the AI-produced code has not been compiled by me**. Review and defend line by line before the call; see `AI_TRANSCRIPTS.md`.
