# Conduit

Conduit is a local-first job queue and media workflow system for shared files. A Go server indexes libraries, serves an embedded Svelte 5 console, and keeps jobs, validation evidence, and change history in SQLite. Outbound Go workers run file operations and FFmpeg on separate hosts. **Original media is read-only by default.** Conduit needs no cloud account, and administration requires an authenticating reverse proxy — there is no Conduit password or anonymous console.

## What it does

- Index libraries and author versioned, branchable media workflows with typed processors.
- Analyze indexed files without scanning, encoding, staging, or queueing.
- Run worker jobs with leases, capability matching, independent server validation, and quarantine for rejected artifacts.
- Review original/result comparisons, measured stream changes, frame quality, and downloads in the browser.
- Install a reviewed result only through an expiring, actor-bound confirmation that preserves an original backup; restore, retire, and purge are separate reviewed operations.
- Protect the library with read-only mounts by default, mount-marker health checks, capacity floors, safety holds, lease fencing, and fail-closed recovery.

## Quick start

Requirements: Linux with Docker Engine and Compose v2.20.2+. Prebuilt images support `linux/amd64` and `linux/arm64`. For a source checkout you also need Go 1.26+, a C compiler, Node 22.12+, and FFmpeg/FFprobe with the codecs listed in [CONTRIBUTING.md](CONTRIBUTING.md).

Start with disposable data and `compose.yaml` from the same revision as your images:

```sh
umask 077
mkdir -p data/media data/staging/incoming data/config data/auth
mkdir -p "$HOME/.config/conduit"
export ADMIN_PROXY_TOKEN_PATH="$HOME/.config/conduit/admin-proxy"
(set -C; openssl rand -hex 32 > "$ADMIN_PROXY_TOKEN_PATH")
export ADMIN_USERS=operator WORKER_ID=worker-1
# Set SERVER_IMAGE and WORKER_IMAGE to a verified digest-qualified pair,
# or set CONDUIT_TAG to a published stable tag.
docker compose -f compose.yaml up -d --pull always --no-build --wait
```

Configure an authenticating HTTPS proxy before exposing the console. See [Deployment](docs/deployment.md) for the proxy configuration, storage layout, mount markers, worker credentials, upgrades, and image publication.

To build and run from source instead:

```sh
make build
```

For local checks, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

- [Deployment](docs/deployment.md) — Docker Compose, authenticating proxy, storage, worker credentials, upgrades and rollback, and image publication.
- [Operating Conduit](docs/operations.md) — analyzing and staging files, building media policies, safety and recovery, capacity holds, and reviewed changes.
- [Architecture](docs/architecture.md) — component boundaries, workflow planning, change control, persistence, and repository ownership.
- [API](docs/api.md) — REST administration API, SSE, workflow settings, analysis, safety, writes, and worker protocol.
- [Production qualification](docs/qualification.md) — verified `v1.0.0` release record, completed gates, fixed defects, and operating boundaries.
- [Roadmap](docs/roadmap.md) — completed delivery gates and guidance for future library expansion.
- [Contributing](CONTRIBUTING.md) — local setup, focused checks, disposable end-to-end lanes, and review expectations.
- [Engineering guidance](AGENTS.md) — invariants and starting points for coding agents and maintainers.
- [Completed handoff](HANDOFF.md) — release handoff status; no active work package.

## Safety first

- Leave replacements disabled until recovery, backup, exclusive-writer access, and local atomic-exchange prerequisites are proven on disposable media.
- Treat queueing as permission to run a job, never as permission to install. Installation requires a fresh comparison, human attestation, and a single-file confirmation.
- Keep workers' `/media` read-only. Verify media and staging markers on every host and investigate holds before resuming.
- Keep proxy credentials, worker tokens, and private operational evidence out of the repository, logs, and browser state.

## License

See [LICENSE](LICENSE).
