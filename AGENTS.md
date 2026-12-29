# Working on Conduit

Start with [HANDOFF.md](HANDOFF.md) for the last verified checkpoint and next decision. Check the current branch and working tree before editing; preserve other contributors’ work. A checkpoint is evidence about one revision, not authorization to deploy it.

## Where to start

| Change | Start here | Check alongside it |
| --- | --- | --- |
| Workflow or preview | [Planner](internal/engine/workflow.go), [preview](internal/processors/preview.go) | [Render](internal/processors/render.go), [track decisions](internal/processors/tracks.go) |
| Scan, analysis or queue | [Scan](internal/server/scan.go), [analysis](internal/server/analysis.go) | [Frozen selections](internal/store/analysis.go), [admission](internal/store/admission.go) |
| Worker or validation | [Protocol](internal/protocol/worker.go), [worker](internal/worker/attempt.go) | [Lease fences](internal/store/workers.go), [upload inventory](internal/server/uploads.go), [finalization](internal/server/finalize.go) |
| Install or recovery | [Review](internal/server/replace.go), [exchange](internal/server/exchange_linux.go) | [Recovery](internal/server/recover_change.go), [ledger](internal/store/ledger.go) |
| API or console | [Routes](internal/server/http.go), [access](internal/server/access.go) | [Client](web/src/api.svelte.ts), [types](web/src/types.ts), [navigation](web/src/App.svelte) |

See [architecture](docs/architecture.md) for ownership and [API](docs/api.md) for contracts. Use [CONTRIBUTING.md](CONTRIBUTING.md) for setup and checks.

## Invariants to preserve

- Analysis uses the indexed revision and resolved workflow branch. It must not scan, encode, enqueue or create scratch media. Keep language decisions local and corrections additive.
- Worker telemetry is not proof. The server independently validates pinned files. Preserve lease and credential-generation checks through the terminal transaction. Never relax identity checks to make a remote upload pass.
- SQLite uses one connection. Close cursors before further queries, keep writes short and keep media I/O outside transactions. Add numbered migrations; never rewrite shipped SQL. `store.Open` can migrate and reconcile state; inspect backups read-only instead.
- Queue approval is not install approval. Preserve authenticated, expiring human review, mount checks, journaled exchanges and fail-closed recovery. Never delete ambiguous files or clear a safety hold to make a test pass.
- Keep proxy credentials out of browser state, worker mounts, logs and commits. Do not inspect local `.env`, `data/` or operator systems for routine development. Use generated fixtures and fresh roots.
- A push to `main` can publish images. Do not push, tag, deploy, mount libraries or operate services without explicit scope. Never infer authorization from a prior session.

## Leaving a checkpoint

Report the checks actually run, failures and untested boundaries. Update [HANDOFF.md](HANDOFF.md) when the verified baseline, blocker or next decision changes. Keep it short and public-safe: no private hosts, paths, titles, credentials, raw logs or environment dumps. Put lasting behavior in the relevant reference document, not in a session diary.
