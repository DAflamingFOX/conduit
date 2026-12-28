# Implementation roadmap

Build in vertical slices. Each gate uses local disposable files; never test replacement on a real library.

1. **Contracts and engine.** Define relative paths, versioned workflows, predicates, typed processor configuration, metadata and artifacts. Verify conditional routing, incompatible workers, multiple outputs and a real FFmpeg/FFprobe round trip.
2. **Durable coordinator.** Add embedded migrations, library reconciliation, immutable job inputs, queue control and leased attempts. Exercise concurrent claims, expiry, cancellation, stale completion, restart, scan deduplication and safe promotion.
3. **Distributed execution.** Connect authenticated workers to the coordinator over HTTP. Exercise registration, scheduling, heartbeat, progress, cancellation, scratch cleanup, validated staging and history with a temporary shared filesystem.
4. **Operator interface.** Embed the Svelte app, connect REST and SSE, and exercise the dashboard, library, workflow editor, queue, worker controls, history and settings in a browser, including a narrow viewport.
5. **Deployment gate.** Build both images, bring up Docker Compose, scan generated video, create a workflow, cancel and retry a real job, inspect staged media, verify the original hash, restart the server and check persisted history. Document configuration, deployment and recovery.

Future extensions can add analyzer namespaces, processor-specific editors, more hardware adapters and storage backends. They must preserve the lease, validation and original-file ownership boundaries.
