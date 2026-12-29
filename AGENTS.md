# Working on Conduit

Conduit is qualified for supervised read-only operation and deployed from stable image tags. Start with [README.md](README.md) for the overview and quick start, then read the document for the area you are changing. Check the current branch and working tree before editing; preserve other contributors’ work. Qualification evidence is release-specific, not authorization to deploy, publish, or write to a library.

## Documentation map

- `README.md` — project overview, quick start and documentation index only. Keep detailed material out of it.
- `docs/deployment.md` — Docker Compose, authenticating proxy, storage, worker credentials, upgrades/rollback and image publication.
- `docs/operations.md` — workflow policy, analysis/staging, safety/recovery, capacity holds and reviewed changes.
- `docs/architecture.md` — component boundaries, workflow planning, change control, persistence and repository ownership.
- `docs/api.md` — HTTP administration API, SSE, workflow configuration and outbound worker protocol.
- `docs/qualification.md` — completed release record, fixed defects, waivers and operating boundaries.
- `docs/roadmap.md` — completed delivery gates and future library guidance.
- `CONTRIBUTING.md` — local setup, focused checks, disposable harnesses and review expectations.
- `HANDOFF.md` — completed status notice; do not append session logs or reopen it as an active handoff.

When behavior changes, update the relevant document in `docs/` and `CONTRIBUTING.md` if setup or checks change. Keep public documents generic and public-safe: no private hosts, paths, titles, credentials, raw logs or environment dumps.

## Where to start

| Change | Start here | Check alongside it |
| --- | --- | --- |
| Workflow or preview | [Planner](internal/engine/workflow.go), [preview](internal/processors/preview.go) | [Render](internal/processors/render.go), [track decisions](internal/processors/tracks.go) |
| Scan, analysis or queue | [Scan](internal/server/scan.go), [analysis](internal/server/analysis.go) | [Frozen selections](internal/store/analysis.go), [admission](internal/store/admission.go) |
| Worker or validation | [Protocol](internal/protocol/worker.go), [worker](internal/worker/attempt.go) | [Lease fences](internal/store/workers.go), [upload inventory](internal/server/uploads.go), [finalization](internal/server/finalize.go) |
| Install or recovery | [Review](internal/server/replace.go), [exchange](internal/server/exchange_linux.go) | [Recovery](internal/server/recover_change.go), [ledger](internal/store/ledger.go) |
| API or console | [Routes](internal/server/http.go), [access](internal/server/access.go) | [Client](web/src/api.svelte.ts), [types](web/src/types.ts), [navigation](web/src/App.svelte) |

## Invariants to preserve

- Analysis uses the indexed revision and resolved workflow branch. It must not scan, encode, enqueue or create scratch media. Keep language decisions local and corrections additive.
- Worker telemetry is not proof. The server independently validates pinned files. Preserve lease and credential-generation checks through the terminal transaction. Never relax identity checks to make a remote upload pass.
- SQLite uses one connection. Close cursors before further queries, keep writes short and keep media I/O outside transactions. Add numbered migrations; never rewrite shipped SQL. `store.Open` can migrate and reconcile state; inspect backups read-only instead.
- Queue approval is not install approval. Preserve authenticated, expiring human review, mount checks, journaled exchanges and fail-closed recovery. Never delete ambiguous files or clear a safety hold to make a test pass.
- Keep proxy credentials out of browser state, worker mounts, logs and commits. Only `/healthz` is public; the backend stays private, proxy identity headers are replaced after authentication, and worker routes remain isolated on their private route.
- Keep consumer media read-only by default. Writes require a local filesystem with proven atomic exchange, verified markers, exclusive writers, an independent backup and explicit authorization.
- A push to `main` can publish images; a manual workflow dispatch promotes an already verified main artifact to a stable tag. Do not push, tag, deploy, mount libraries or operate services without explicit scope. Never infer authorization from a prior session.

## Checks and handoff

Run checks that cover the change; use generated fixtures and fresh roots for integration work. The normal full checks are `make check`, `make test`, `make build`, and `go test -race -count=1 ./...`; `bash scripts/smoke-compose.sh` covers the standalone packaged lane, with `--prebuilt`, `--interactive`, `--interactive-writable` and `--upgrade` modes in [CONTRIBUTING.md](CONTRIBUTING.md). Never treat a skipped or unrun browser, filesystem or media case as passed.

Report the checks actually run, failures and untested boundaries. Put lasting behavior in the relevant reference document, not in a session diary. Update [Production qualification](docs/qualification.md) only when a new release or qualification run changes the verified record.
