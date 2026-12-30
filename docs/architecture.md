# Conduit architecture

Conduit is a working name. A single Go server coordinates outbound-only Go workers. No broker, object store, cloud API or browser connection to a worker is needed. The Svelte administration app is compiled into the server. SQLite in `/config` is authoritative; run one server per database. Use a local disk for SQLite, not the network share.

## Boundaries

- The server indexes regular files beneath `/media`, stores relative paths and runs registered analyzers. `file.*` metadata is always available. The media adapter uses FFprobe for `media.*`. A failed media probe must not hide a generic file.
- A library is a named directory with an extension allowlist (media containers by default). Scans apply the captured allowlist before hashing or probing and reconcile removed and changed files. A workflow version is an immutable rule plus a sequence of typed processor configurations. Automatic rules are opt-in; manual queueing also checks eligibility. Jobs pin the source revision and workflow version. A scan cannot launch the same revision/version twice. Retry creates another attempt of the same job, never a new workflow snapshot.
- The engine handles predicates, order, capabilities and artifact routing, not codec policy. Processors consume a file and write a distinct output. A step can consume the original or an earlier result. Each step can publish an output or keep it local to the attempt. No arbitrary shell commands. New file types can register analyzers and processors without changing scheduling.
- Each worker authenticates every request with its own ID-bound bearer key. The server stores credential digests and checks credential generation, session and lease ownership before accepting updates. A pause stops new assignments; rotation or revocation also invalidates the session and cancels active work. Workers poll for one compatible lease and heartbeat during processing, upload and validation. Expiry permits bounded recovery. Heartbeats may report cgroup v2 CPU and memory usage; the server retains a bounded volatile 60-second window in memory for the console and never trusts it as validation evidence.
- `/media` is read-only on workers. Scratch space is per-worker `/cache`. Workers see only `/staging/incoming`, not server results. Before reporting completion they transfer the planned outputs to an attempt-specific directory. The server checks source identity and the exact output set and validates in private staging. Only accepted outputs become successful artifacts. Rejected candidates have separate quarantine and retention records.
- The console, REST API and SSE require an authenticated allowlisted actor asserted by a trusted proxy with a server-only proxy key. Keep the backend private; a private network alone is not authentication. SSE broadcasts invalidations, not data: clients refresh snapshots on connection and after changes. Detailed reports, safety events, analysis items and file changes load separately.

## Workflow planning

Branches select one of two ordered paths using indexed metadata and then rejoin. Validation checks both paths before saving. Execution compiles only the selected path to file operations and capability requirements. A branch can use files from its parent, but its own files are private to that branch. Settings flow through a join; the last node of each kind determines the settings consumed by subsequent matching processors.

Analysis freezes the indexed revisions, scan generation and workflow version. It projects the selected operations without executing them. Correctable track decisions use local probe evidence and additive per-file protections. Queue submission rechecks the selected rows and pins the reviewed stream fingerprint. Unknown previews are not proof of compliance. The estimate uses comparable completed jobs; admission instead uses the resolved operation budgets.

Media settings are configuration, not intermediate encodes. A mux starts from the source, optionally cuts a local sample, and applies the selected track and encoding policy. A size retry starts again from that same input and stays within one lease. Worker trial evidence is diagnostic. The server reconstructs the plan, regenerates any sample, checks staged output independently and records per-artifact decisions and hashes. A matching stream tag alone cannot establish managed stereo mix provenance.

## Storage and change control

The review inbox selects successful, independently checked, unconsumed replacement artifacts against the current index and workflow version. Its count does not load reports. Validation records the measured stream mapping and pairs SSIM scores with source presentation times before frame retiming. The bounded findings bind a digest of ordered low-frame pages, published with the fenced completion. Missing or inconsistent pages block installation. Eligible pre-upgrade pairs can acquire supplemental evidence after fresh validation without rewriting historical reports.

Comparison sessions are ephemeral and actor-bound. The server hashes both files on open, rechecks the snapshot and pinned file identities on seeks, and serves original bytes from checked descriptors. Only an attested comparison can issue a single-file install review. Migration 007 invalidates prior unconsumed install approvals, not journal recovery. No review is needed for workers to claim new jobs.

Health monitors check root identity, capacity and configured volume markers. Stale measurements prevent admission. Claims account for active reservations, shared pools and free-space floors. Terminal attempt transitions release reservations. Worker and workflow-version trips persist independently of operator pauses and server drain.

An installation requires a direct full-file render, server policy approval and explicit review. A single-use review binds an actor, action, ordered selection and observed evidence. The server journals intent before preparing a sibling file, verifies content and metadata and uses atomic exchange to retain the original. It verifies the installed file against the original before committing the new index and managed digest. Restore exchanges the verified pair back. Retiring staged output and purging expired backups are distinct from installation and never alter historical validation evidence.

Changes are serial, not a transaction across files. Recovery uses recorded identities and hashes, not names alone. Uncertain files remain blocked for attention; unstarted work does not automatically continue after a restart. Managed installed and restored revisions are suppressed from automatic processing.

## Persistence and failure handling

SQLite migrations ship with the binary. A server lifetime lock protects the database. Before upgrading a populated database, the server creates a private SQLite backup and checks its integrity and prior schema version. This does not replace a [coordinated offline backup](deployment.md#upgrade-and-rollback). Short transactions serialize claims, completions, retries and queue edits; validation and hashing occur outside those transactions. The server resumes from the queue and expires abandoned leases; workers have no authoritative local state. Interrupted analyses retain partial reports but cannot queue.

## Repository

- `cmd/server`, `cmd/worker`: composition, environment, signals.
- `internal/engine`: portable workflow contracts, selection and execution.
- `internal/processors`: built-in filesystem and FFmpeg adapters, discovery and validation.
- `internal/protocol`: shared worker API messages.
- `internal/safefile`: regular-file access shared by scanners, processors and workers, including NFS write delegation handoff.
- `internal/store`: SQLite migrations and durable state transitions.
- `internal/server`: scanning, finalization, REST, SSE and scheduling.
- `internal/worker`: outbound client and execution lifecycle.
- `web`: Svelte 5, TypeScript, Tailwind CSS and Vite; Go embed entry point.
- `docs`: deployment, operations, architecture, API, qualification record and delivery roadmap.
