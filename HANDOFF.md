# Conduit handoff — completed

**Status: complete (2026-12-29).** No active work package, blocker, or pending handoff remains. Production runs the stable `v1.0.0` image pair in supervised read-only mode with writes disabled, manual workflows only, automatic scans and purge off, and retained originals/backups.

See:
- [Production qualification](docs/qualification.md) — verified release record, completed gates, fixed defects and boundaries.
- [Deployment](docs/deployment.md) — Compose, proxy, storage, credentials, upgrades and publishing.
- [Operating Conduit](docs/operations.md) — workflows, analysis, safety, capacity and reviewed changes.
- [Engineering guidance](AGENTS.md) — invariants and starting points for future changes.

Any future write window, backup retirement, upgrade, new library, or publication requires explicit authorization and the checks in [Deployment](docs/deployment.md) and [Operating Conduit](docs/operations.md). This document is not authorization to access a library or publish images.
