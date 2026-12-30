# Deploying Conduit

This guide covers Docker Compose deployment, authenticating proxy setup, persistent storage, worker credentials, upgrades, and image publication. For workflow authoring and day-to-day review guidance see [Operating Conduit](operations.md). For local development checks see [CONTRIBUTING.md](../CONTRIBUTING.md).

## Start with Docker Compose

Use a current Docker Engine and Compose v2.20.2+. The server and worker run on Linux amd64 and arm64. No local registry or build tools are needed on the deployment host.

### Prepare a fresh deployment

Start with disposable inputs. Use `compose.yaml` from the same revision as your images. In a dedicated directory containing that file:

```sh
umask 077
mkdir -p data/media data/staging/incoming data/config data/auth
# Create once outside the checkout and worker credential directory.
mkdir -p "$HOME/.config/conduit"
export ADMIN_PROXY_TOKEN_PATH="$HOME/.config/conduit/admin-proxy"
(set -C; openssl rand -hex 32 > "$ADMIN_PROXY_TOKEN_PATH")
export ADMIN_USERS=operator WORKER_ID=worker-1
```

Keep these nonsecret settings available to every Compose command (or put them in a private `.env`). The proxy key must be a separate 0600 file readable by the server UID; Compose maps it to `ADMIN_PROXY_TOKEN_FILE` on the server. `ADMIN_USERS` is a nonempty comma-separated list of exact, case-sensitive user names, not a wildcard. Configure the proxy below before using the console.

**Prebuilt pair:** use `conduit-images.json` from a successful [image workflow](https://github.com/DAflamingFOX/conduit/actions/workflows/images.yml) for the intended revision. Verify the revision, both image digests, platforms and OCI revision labels. Set `SERVER_IMAGE` and `WORKER_IMAGE` to its `server` and `worker` digest-qualified references. These override `CONDUIT_TAG` (shared `sha-<full-commit-sha>`, `latest`, `stable`, or a published `vMAJOR.MINOR.PATCH`; fallback `local`). `latest` tracks the most recent successful main push, and `stable` tracks the most recently promoted `vMAJOR.MINOR.PATCH` tag. Do not mix revisions or rely on automatic updates.

```sh
docker compose -f compose.yaml up -d --pull always --no-build --wait
```

**Source checkout:** with the same configuration, `docker compose up --build -d --wait` also loads `compose.override.yaml`, building `conduit-server:local` and `conduit-worker:local`. Use `-f compose.yaml` explicitly to avoid the override when running prebuilt images. See [upgrades](#upgrade-and-rollback) before changing an existing installation.

## Authenticate the console

Keep the backend private (`127.0.0.1:8080` by default). Only `GET /healthz` is public. Direct UI, API and event requests without valid proxy credentials are denied, even over SSH or a VPN. Use HTTPS for browsers and loopback or an encrypted private hop upstream. Firewall the backend against direct administrative traffic. Allow worker traffic only through a separate private route.

Example for Caddy on the same host (replace the example domain). Generate a password hash interactively with `caddy hash-password`. Provide `CONDUIT_OPERATOR_HASH` and the trimmed contents of the proxy key as `CONDUIT_PROXY_TOKEN` **to Caddy at runtime**, not in the repository or browser. Protect proxy configuration, logs and process environment. The authenticated username must match `ADMIN_USERS`.

```caddyfile
conduit.example.org {
    route {
        @worker path /api/worker /api/worker/*
        respond @worker 404
        basic_auth {
            operator {$CONDUIT_OPERATOR_HASH}
        }
        reverse_proxy 127.0.0.1:8080 {
            header_up Host {http.request.hostport}
            header_up -Authorization
            header_up X-Conduit-Proxy-Token {env.CONDUIT_PROXY_TOKEN}
            header_up X-Conduit-User {http.auth.user.id}
            flush_interval -1
        }
    }
}
```

The two header assignments must **replace**, not append to, any client-supplied values after authentication. Never trust a forwarded IP or user header alone. Preserve Host and stream `/api/events` without buffering. Event connections renew at least every five minutes. If access is denied, authenticate again at the proxy and reconnect in the console. Administrative mutations are audited with actor, route, resource identifiers, time and outcome, not request bodies.

## Storage and access

Compose reads overrides from the environment or a local `.env`. Paths refer to the Docker host. Keep these directories disjoint and keep SQLite on a local disk. Mount the same content under the same relative paths on every host.

| Compose variable | Default on host | Container access |
| --- | --- | --- |
| `MEDIA_PATH` | `./data/media` | `/media`, read-only for workers and by default the server |
| `STAGING_PATH` | `./data/staging` | Server `/staging` read/write; workers only `/staging/incoming` on that same filesystem |
| `CONFIG_PATH` | `./data/config` | Server only, `/config/conduit.db` and SQLite WAL |
| `AUTH_PATH` | `./data/auth` | Server creates `worker-token`; worker reads it under `/run/conduit` |
| Worker scratch | Private anonymous Docker volume | `/cache`, one per container, not a shared path |

The containers drop Linux capabilities and have read-only root filesystems. With the default `CONDUIT_USER=0:0`, let Docker create the writable bind directories. For an unprivileged host user, **before first start** create `data/{auth,config,staging/incoming,media}` as that user and set `CONDUIT_USER=1000:1000` (substitute the actual UID:GID). Ensure that user can read media and write the other directories. For SELinux-enabled Docker hosts, assign suitable container access labels to the dedicated mounts. Do not relabel a whole home directory. Size the cache for all intermediates in a job and staging for retained results. Remove unneeded anonymous scratch volumes with `docker compose down -v` when stopping this stack.

`BIND_ADDRESS` and `PORT` control backend publication. Without volume checks, use local staging only. For production, independently provision a small regular marker under media and another at `STAGING_PATH/incoming/.conduit-volume`. Set **all three** on server and workers: `MEDIA_CHECK_PATH` (relative to media), `MEDIA_CHECK_SHA256` and `STAGING_CHECK_SHA256` (hex digests of the respective files). Verify the mounts before recording the digests. Never create a missing marker to bypass a failed check. An immutable existing test file can serve as a canary on a read-only trial mount.

## Worker credentials

The server generates `AUTH_PATH/worker-token` on first boot if absent. `WORKER_TOKEN_FILE` (or explicit `WORKER_TOKEN`, which takes precedence) seeds **one** ID once, not a universal key. Compose binds `BOOTSTRAP_WORKER_ID` to `WORKER_ID` (default `worker-1`). Changing a file or restarting does not rotate a stored credential or reactivate a revoked one.

For each additional worker, issue a key in **Workers**, save the one-time value privately and mount only that worker's key read-only. Use a unique stable `WORKER_ID`, optional `WORKER_NAME`, a private `CACHE_DIR`, the same read-only media and writable staging **incoming** mounts, and `SERVER_URL` pointing to the private worker endpoint. Use the matching digest-pinned worker image. Never scale a service with a shared ID or credential. Rotation and revocation invalidate sessions, pause registered workers and cancel active work. Install the new key, restart that worker, verify registration, then deliberately resume and retry as appropriate.

## Upgrade and rollback

1. Record current image references and configuration. Drain, wait for idle jobs, scans, analysis and changes, then stop workers and server. On older versions pause workers and disable scheduled scans first.
2. Make and verify a coordinated offline backup of the entire config directory, credentials, staging, media backup inventory and matching filesystem state. Keep the previous images. Do not rely on a live copy of `conduit.db`.
3. Before importing an older installation, explicitly bind the bootstrap credential to one existing worker ID (`WORKER_ID` in Compose, `BOOTSTRAP_WORKER_ID` on a standalone server). Resolve ambiguous identities before upgrading. Reissue separate keys to other workers. Provision admin authentication and mount checks.
4. Start the new pinned server first. Run one server per DB. Before a pending migration of an existing populated database the server takes a verified SQLite backup under `/config/backups/`; allow space for this. It is not a coordinated rollback copy. Check history, holds and outstanding changes, then start matching workers, verify identities and capabilities and resume deliberately.
5. To roll back, stay idle, stop both roles, restore **all matching offline state** including credentials and filesystem changes, and start the prior pair server first. Never run older binaries against a migrated database.

## Publish images

The image workflow checks code and exercises standalone Compose on native Linux amd64 and arm64. Pull requests do not publish. With Docker Hub publishing configured (`DOCKERHUB_NAMESPACE` repository variable and `DOCKERHUB_TOKEN` secret), main builds target `sha-<full-commit-sha>` and advance `latest` to the most recent verified main-push pair. Platform-specific tags are build inputs, not deployment pins. Use only a verified pair from the `conduit-images` Actions artifact. A manual stable promotion on current main assigns a `vMAJOR.MINOR.PATCH` alias to the existing verified pair without rebuilding and advances `stable` to match that tag. A Git tag push does not publish a release.
