# Conduit architecture

Conduit is a working name. A single Go server coordinates outbound-only Go workers. No broker, object store, cloud API or browser connection to a worker is needed. The Svelte administration app is compiled into the server. SQLite in `/config` is authoritative; run one server per database. Use a local disk for SQLite, not the network share.

## Boundaries

- The server indexes regular files beneath `/media`, stores relative paths and runs registered analyzers. `file.*` metadata is always available. The media adapter uses FFprobe for `media.*`. A failed media probe must not hide a generic file.
- A library is a named directory. Scans reconcile removed and changed files. A workflow version is an immutable rule plus a sequence of typed processor configurations. Automatic rules are opt-in; manual queueing also checks eligibility. Jobs pin the source revision and workflow version. A scan cannot launch the same revision/version twice. Retry creates another attempt of the same job, never a new workflow snapshot.
- The engine handles predicates, order, capabilities and artifact routing, not codec policy. Processors consume a file and write a distinct output. A step can consume the original or an earlier result. Each step can publish an output or keep it local to the attempt. No arbitrary shell commands. New file types can register analyzers and processors without changing scheduling.
- Workers authenticate with a shared bearer secret, advertise supported operations and hardware, poll for one compatible lease, heartbeat even while busy, and report progress. The server can pause assignment to a worker without interrupting its current work. An opaque lease token binds updates to the current worker and attempt. Expiry closes the attempt and permits bounded recovery. Cancellation fences further writes; workers interrupt child processes and discard temporary data.
- `/media` is read-only on workers. Scratch space is per-worker `/cache`. Both services see the same `/staging`. Workers transfer completed outputs to attempt-specific paths there **before** reporting completion. The server derives trusted paths, checks source identity and the exact expected output set, and independently validates outputs. Only accepted results enter history as successful. Default behavior is to retain the staged result, never overwrite a source. Explicit replacement is a separate server action requiring operator opt-in, a compatible result, revalidation, a backup and atomic promotion on the original filesystem.
- The administrator REST API serves the UI. Worker endpoints require a secret not sent to browsers. Bind the administrative port to loopback by default; use a trusted private network or an authenticated TLS proxy for remote access. SSE broadcasts invalidations, not the database: clients fetch fresh snapshots on connection and after changes. Lost events do not affect job ownership or durability.

## Workflow planning

Branches select one of two ordered paths using indexed metadata and then rejoin. Validation checks both paths before saving. Execution compiles only the selected path to file operations and capability requirements. A branch can use files from its parent, but its own files are private to that branch. Settings flow through a join; the last node of each kind determines the settings consumed by subsequent matching processors.

Media settings are configuration, not intermediate encodes. A mux starts from the source, optionally cuts a local sample, and applies the selected track and encoding policy. A size retry starts again from that same input and stays within the job lease. The server reconstructs the same plan, regenerates any sample and validates the staged output. A mux is never eligible for source replacement.

## Persistence and failure handling

SQLite migrations ship with the binary. Transactions serialize claims, completions, retries and queue edits. Attempts include worker, timestamps, outcome and diagnostics. The database stores workflow snapshots, source identities, artifact records, settings and worker last-seen times. A process crash cannot turn an expired attempt into a successful one. The server resumes from the queue and expires abandoned leases; workers have no authoritative local state. Shutdown cancels background work and stops accepting HTTP traffic. Replacement and processing are separate operations so a failed processor cannot touch originals.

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
- `docs`: operator-facing design and delivery roadmap.
