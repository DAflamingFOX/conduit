# Implementation roadmap

Build in vertical slices. Each gate uses local disposable files; never test replacement on a real library.

1. **Contracts and engine.** Define relative paths, versioned workflows, predicates, typed processor configuration, metadata and artifacts. Verify conditional routing, incompatible workers, multiple outputs and a real FFmpeg/FFprobe round trip.
2. **Durable coordinator.** Add embedded migrations, library reconciliation, immutable job inputs, queue control and leased attempts. Exercise concurrent claims, expiry, cancellation, stale completion, restart, scan deduplication and safe promotion.
3. **Distributed execution.** Connect authenticated workers to the coordinator over HTTP. Exercise registration, scheduling, heartbeat, progress, cancellation, scratch cleanup, validated staging and history with a temporary shared filesystem.
4. **Operator interface.** Embed the Svelte app, connect REST and SSE, and exercise the dashboard, library, workflow editor, queue, worker controls, history and settings in a browser, including a narrow viewport.
5. **Readiness gates.** Check dry-run analysis against execution, review language uncertainty and no-op detection, and inspect worker trials separately from server validation. Simulate mount loss, capacity exhaustion, lease expiry and safety holds. Exercise interrupted installations, batch failure, restore, retention and staged retirement on disposable files. Deny anonymous administration and stale worker keys. Test upgrade and rollback with a coordinated offline copy.
6. **Deployment gate.** Build both images, bring up standalone Compose, scan generated video, analyze, cancel and retry a real job, inspect staged media, verify the original hash, restart the server and check persisted history. Require matching revisions and both platform digests before deploying a pair. Do not infer a release or permission to change a library from passing tests.

## Before considering a real library

- First prove the comparison gate on disposable media. Exercise automatic and manual queueing, measured track removals, low-frame seeks, local download fallback, cancellation and stale sessions. Confirm one replacement, verify the retained original by hash and restore it. A passing encode or a previous isolated trial does not authorize expanding the pilot.

- Prove independent recovery, authenticate the proxy, restrict direct access and verify mount identities, capacity and health. Use a separate instance and database, read-only media mounts, manual workflows, no scheduled scans, no installation and no automatic purge.
- After operator authorization, index and analyze first. Review all proposed drops, uncertain decisions and storage budgets. Stratify 50–100 samples (or all if fewer) by codec, dynamic range, resolution, bitrate, language, subtitle type and complexity. Check beginning, middle and end scenes. Stage 20–30 complete titles across the same groups.
- Inspect video, seeking, sync, HDR, language switching, surround, stereo, forced subtitles and fonts in actual playback clients. Require human acceptance and no unexplained loss, failed checks, capacity trips or hash mismatches.
- Rehearse install, crash recovery and batch restore on disposable copies, verifying hashes. A writable cutover needs separate authorization, a fresh snapshot and an exclusive maintenance window. Start with one reviewed file; prove restore, then limit installations to ten reviewed files per day. Stop on anomalies. Leave workers read-only, uncertain results staged and automatic backup purge off.

Future extensions can add analyzer namespaces, processor-specific editors, more hardware adapters and storage backends. They must preserve the lease, validation and original-file ownership boundaries.
