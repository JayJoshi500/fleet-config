# Fleet Config Service

A small configuration service for a fleet of remote devices: a Go **Config API**
(SQLite, versioned configs, optimistic concurrency, rollback, long-poll), a plain
HTML/JS **operator UI**, a Go **device agent**, and **k3s manifests** tying them together.
Design decisions and trade-offs are in [DESIGN.md](DESIGN.md).

> ## ⚠️ Read this first — status of this submission
> This repository was written **without access to a Go toolchain, Docker or a cluster**
> (offline sandbox). Nothing in it has been compiled, run or deployed yet. I did statically check
> the YAML and the UI JavaScript, and re-read the Go code, but **expect to fix a few compile-level
> slips on the first `go test`**. Known gaps are listed at the end. Step 0 below is required.

## Step 0 — generate `go.sum` (one time)

The only third-party dependency is the pure-Go SQLite driver `modernc.org/sqlite`.
`go.sum` could not be generated offline, so run once and commit the result:

```bash
go mod tidy
git add go.mod go.sum && git commit -m "Add go.sum"
```
(The Dockerfiles also run `go mod tidy`, so image builds work even before you commit it.)

## Tests

```bash
go test ./...          # needs Go 1.23+; add -race to check data races
```
* `internal/validate` – table tests for the config rules.
* `internal/api` – **HTTP + real SQLite** tests: CRUD/status codes, ETag/304, 409 on stale writes,
  428 without a base version, 422 field errors, rollback, pagination, 10 concurrent writers → exactly one wins,
  long-poll wake-up.
* `internal/agent` – applies/persists, conditional requests, rejects invalid config, keeps config during outage,
  bounded backoff, no hot loop, clean stop, offline start from disk.

## Run locally (3 terminals)

```bash
make run-api      # :8080, demo data seeded into ./.state/fleet.db
make run-ui       # :3000, proxies /api to :8080   → open http://localhost:3000
make run-agent    # simulates device 1, state in ./.state/agent-1/applied.json
```

On Windows Command Prompt, run one script per terminal:
```bat
scripts\run-api.bat
scripts\run-ui.bat
scripts\run-agent.bat
```

## Deploy on a fresh k3s machine

```bash
curl -sfL https://get.k3s.io | sh -            # 1. k3s (Traefik + local-path included)
# 2. Docker (or any builder) is needed once to build the images, e.g. on Ubuntu:
sudo apt-get install -y docker.io git
git clone <this repo> && cd fleet-config
./scripts/build-images.sh                      # 3. build 3 images, import into k3s (no registry)
./scripts/deploy.sh                            # 4. apply manifests, wait until ready
```
Then open `http://<machine-ip>/`. Everything lives in namespace `fleet`.
The demo seed creates site *North Sea Platform A* with `cam-01`, `cam-02`, `sensor-01`;
StatefulSet pods `agent-0..2` simulate devices 1..3.

## Demo script

| Show | Do |
|---|---|
| Browse | UI home page lists the site and its three devices |
| Edit + validation | Open `cam-01`, set capture interval to `2` → error appears **next to the field**, edits are kept. Fix to `60`, enter a name, Save → v2 |
| Agent picks it up | `sudo k3s kubectl -n fleet logs -f agent-0` → `applied device=cam-01 version=2` within seconds (long poll) |
| Conflict | Open `cam-01` in **two tabs**. Save in tab A. Save in tab B → conflict panel shows who changed what, plus a diff of what your save would do; choose *Keep my edits* or *Discard* |
| History + diff | *Diff vs vN* on any row |
| Rollback | *Roll back to this* → confirm → a **new** version with the old content appears |
| API conflict | `curl -i -X PUT localhost/api/devices/1/config -H 'X-User: me' -H 'If-Match: "1"' -d '{"config":{...}}'` → `409` with the current version |
| Cheap polling | `curl -i localhost/api/devices/1/config -H 'Authorization: Bearer local-default-change-me'` then repeat with `-H 'If-None-Match: "N"'` → `304` |
| Outage recovery | `kubectl -n fleet delete pod -l app=api` → agents log `fetch failed; keeping last good config` with growing, jittered retry delays, then `api reachable again`; data survives (PVC) |
| Offline start | `kubectl -n fleet scale deploy/api --replicas=0`, then `kubectl -n fleet delete pod agent-0` → it restarts and logs `loaded local config` |
| Invalid config never applied | `go test ./internal/agent -run NeverApplies -v` (the API itself refuses to store invalid configs, so this is proven at the agent level) |
| Graceful shutdown | `kubectl -n fleet delete pod -l app=api` and read the API log: `shutting down` … `bye` |

Useful API calls (all writes need `X-User`):
```bash
curl localhost/api/sites
curl localhost/api/devices/1                       # device + current config
curl 'localhost/api/devices/1/versions?limit=5'    # newest first; use next_before as ?before=
curl -X POST localhost/api/devices/1/rollback -H 'X-User: me' -d '{"to_version":1,"base_version":3}'
```
The agent read path requires the bearer token from the `fleet-secrets` Secret
(a **clearly marked local default**; see `deploy/k8s/secret.yaml` to replace it).

## Layout

```
cmd/api cmd/ui cmd/agent     binaries (+ a Dockerfile each)
internal/validate            config rules shared by API and agent
internal/store               SQLite, embedded migrations
internal/api                 HTTP handlers, long-poll hub, tests
internal/agent               device simulator logic + tests
deploy/k8s                   Kustomize: namespace, secret, api, ui, agents, ingress, network policies
scripts/                     build-images.sh, deploy.sh
```

## Known gaps (honest list)

* **Never compiled or deployed** (see the top). Treat the first run as the real test.
* `go.sum` missing until Step 0.
* **Stretch goals chosen:** push updates (long poll) and security hardening. No metrics, CI, staged rollout,
  audit search UI or gRPC.
* UI has no create/edit/delete for sites and devices (the API does; use `curl`).
* API is single-replica by design (SQLite + in-process long-poll hub) and uses `Recreate`, so a
  rollout has a short gap. Agents ride it out with backoff.
* No authentication for operators (out of scope); the agent bearer token is a shared secret, not per-device identity.
* Ingress has no host name (works by IP); add a `host:` to bind one.
* The AI transcript is not included yet — see `AI_TRANSCRIPTS.md`.
