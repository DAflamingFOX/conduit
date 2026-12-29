# Delivery roadmap — completed

**Status: completed for Conduit `v1.0.0` (2026-12-29).** The gates below record how the application was built and qualified. See [Production qualification](qualification.md) for the release record and [Operating Conduit](operations.md) / [Deploying Conduit](deployment.md) for current guidance.

## Completed delivery gates

- [x] **Contracts and engine.** Define relative paths, versioned workflows, predicates, typed processor configuration, metadata and artifacts. Verify conditional routing, incompatible workers, multiple outputs and a real FFmpeg/FFprobe round trip.
- [x] **Durable coordinator.** Add embedded migrations, library reconciliation, immutable job inputs, queue control and leased attempts. Exercise concurrent claims, expiry, cancellation, stale completion, restart, scan deduplication and safe promotion.
- [x] **Distributed execution.** Connect authenticated workers to the coordinator over HTTP. Exercise registration, scheduling, heartbeat, progress, cancellation, scratch cleanup, validated staging and history with a temporary shared filesystem.
- [x] **Operator interface.** Embed the Svelte app, connect REST and SSE, and exercise the dashboard, library, workflow editor, queue, worker controls, history and settings in a browser, including a narrow viewport.
- [x] **Readiness gates.** Check dry-run analysis against execution, review language uncertainty and no-op detection, and inspect worker trials separately from server validation. Simulate mount loss, capacity exhaustion, lease expiry and safety holds. Exercise interrupted installations, batch failure, restore, retention and staged retirement on disposable files. Deny anonymous administration and stale worker keys. Test upgrade and rollback with a coordinated offline copy.
- [x] **Deployment gate.** Build both images, bring up standalone Compose, scan generated video, analyze, cancel and retry a real job, inspect staged media, verify the original hash, restart the server and check persisted history. Require matching revisions and both platform digests before deploying a pair. Do not infer a release or permission to change a library from passing tests.

## Real-library readiness

The `v1.0.0` release qualified the complete application on generated media and a controlled read-only library, then completed a supervised install/restore canary and two further installs. The operator accepted the reduced five-clip sample and waived native arm64 post-publication smoke because no arm64 systems were available; see [Production qualification](qualification.md). Before expanding to a new library, beginning any write window, or changing policy:

- Prove comparison, playback, install, crash recovery, batch restore and independent backup on disposable copies before changing a library.
- Prove independent recovery, authenticate the proxy, restrict direct access and verify mount identities, capacity and health. Use a separate instance and database, read-only media mounts, manual workflows, no scheduled scans, no installation and no automatic purge.
- After explicit authorization, index and analyze first. Review all proposed drops, uncertain decisions and storage budgets. Stratify samples by codec, dynamic range, resolution, bitrate, language, subtitle type and complexity; check beginning, middle and end scenes in the operator's actual playback clients.
- Require human acceptance and no unexplained loss, failed checks, capacity trips or hash mismatches. A writable cutover needs separate authorization, a fresh snapshot and an exclusive maintenance window. Start with one reviewed file; prove restore, then limit installations to ten reviewed files per day. Stop on anomalies. Leave workers read-only, uncertain results staged and automatic backup purge off.

Future extensions can add analyzer namespaces, processor-specific editors, more hardware adapters and storage backends. They must preserve the lease, validation and original-file ownership boundaries.
