# Contributing to Conduit

Read the [engineering invariants](AGENTS.md) and [architecture](docs/architecture.md) before changing a cross-component contract. Keep changes scoped to one behavior and include the affected clients, tests and documentation.

## Local setup

Use Linux with `/proc`, Go 1.26 with CGO and a C compiler, Node.js 22.12+ with npm, FFmpeg and FFprobe. Media tests need libsvtav1, libx264, libx265, AAC, libopus, SSIM and scdet. Run commands from the repository root.

```sh
make console       # install web dependencies as needed and build embedded assets
make check         # console build, Svelte/TypeScript checks and go vet
make build         # server and worker binaries in bin/
make test          # repository Go tests, including media integration tests
```

Build the console before direct Go commands on a fresh checkout. Edit `web/src/`, not generated `web/dist/`. For a focused iteration, choose the relevant command rather than running every gate:

```sh
go test -count=1 ./internal/engine ./internal/processors -run 'Graph|Preview|Render|Track'
go test -race -count=1 ./internal/server ./internal/store -run 'Analysis|Upload|Lease|Credential|Recovery'
go test -race -count=1 ./internal/safefile ./internal/worker ./internal/protocol
npm --prefix web run check
```

For a regression, exercise the observable failure and the safety check that must still reject invalid input. Use temporary paths and generated media. Check verbose test output for missing dependencies before claiming media coverage. For UI changes, exercise the real workflow at desktop and mobile widths.

## Disposable end-to-end checks

With Docker Compose v2, Bash, curl, jq, OpenSSL, `sha256sum` and the media tools installed:

```sh
bash scripts/smoke-compose.sh
```

The [smoke script](scripts/smoke-compose.sh) builds local images, uses a unique Compose project and temporary bind mounts, and tests authenticated analysis, cancellation, retry, validation and restart. Keep loopback port 18649 free. Do not substitute a bare `docker compose up` or `down` against a developer’s environment.

For browser work, run `bash scripts/smoke-compose.sh --interactive` instead. Port 18650 hosts a temporary authenticated proxy. Open the single-use URL from the private file named by the script. Do not share the URL. Enter `logout` to revoke access and `stop` to tear down. Use `--interactive-writable` only for install/restore checks on the script’s generated media.

## Review and release

Describe the behavior change, commands run, skipped coverage, migration or rollback implications and any remaining risks. Update the [API](docs/api.md) for wire changes, the [deployment](docs/deployment.md) or [operations](docs/operations.md) docs for operator-visible behavior, and [README](README.md) only when overview or quick-start content changes. Keep deployment-specific information out of patches and issue reports.

The [image workflow](.github/workflows/images.yml) tests both native architectures. A successful build is not a deployment approval. See [publishing](docs/deployment.md#publish-images) for the paired-image release process, [qualification](docs/qualification.md) for the verified release record, and the [roadmap](docs/roadmap.md) for delivery and library-expansion gates.
