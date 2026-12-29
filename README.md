# Conduit

A local-first job queue for shared files. A Go server indexes libraries, serves a Svelte 5 console and keeps jobs in SQLite. Outbound Go workers run file operations and FFmpeg. **Original media is read-only by default.** There is no external API, telemetry or account requirement. Conduit is a working name; the code is MIT licensed.

## Start with Docker Compose

Use a current Docker Engine and Compose v2.20.2+. The server and worker run on Linux amd64 and arm64. No local registry or build tools are needed on the deployment host.

### Run prebuilt Docker Hub images

On the server, download just `compose.yaml` into a dedicated directory. The default images are [daflamingfox/conduit-server](https://hub.docker.com/r/daflamingfox/conduit-server) and [daflamingfox/conduit-worker](https://hub.docker.com/r/daflamingfox/conduit-worker).

```sh
mkdir -p conduit/data/media && cd conduit
curl -fSL https://raw.githubusercontent.com/DAflamingFOX/conduit/main/compose.yaml -o compose.yaml
# Optionally set MEDIA_PATH=/srv/media in .env before starting.
docker compose up -d --pull always --no-build --wait
docker compose logs --tail 20 worker
```

The dashboard is bound to the server's loopback address. For remote testing, run `ssh -N -L 18080:127.0.0.1:8080 user@your-server` from your workstation and open **http://127.0.0.1:18080**. Do not expose the unauthenticated dashboard to the internet.

Repeat `docker compose up -d --pull always --no-build --wait` to update. Both services share `CONDUIT_TAG` (default `latest`). Pin a tested pair by setting `CONDUIT_TAG=sha-<full-commit-sha>` or a published `vX.Y.Z` tag in `.env`. To switch versions, back up the database first; older binaries may not accept newer schemas.

### Build from a source checkout

The repository includes `compose.override.yaml`, automatically loaded for local builds. It builds and tags `conduit-server:local` and `conduit-worker:local` instead of pulling the published images. To use Hub images inside a checkout, pass `-f compose.yaml` explicitly to every Compose command.

```sh
mkdir -p data/media
# Put a test video in data/media, or set MEDIA_PATH to an existing directory.
docker compose up --build -d --wait
docker compose logs -f worker
```

Open **http://127.0.0.1:8080**. The server creates a random worker credential on first boot. The worker reads it from a separate read-only mount and automatically registers. `docker compose down` stops the services without removing the library, database, credentials or staged outputs. The image build needs access to package registries; the running application needs only local storage and a network between server, workers and browser.

### Process a file

1. **Libraries → Add library**: name the library and set its folder to `.` for the media mount or a relative subdirectory such as `films`. Click **Scan**. Expand a file row for metadata. Library roots cannot overlap; directory symlinks are not followed.
2. **Workflows → New workflow**: name it, change **Processor** to **Transcode video**, and choose the encoder, CRF, preset and container. The editor adds a video rule. Keep **Publish output** checked. Optionally add a thumbnail step with its own ID. Click **Create workflow**.
3. **Libraries**: select matching files, choose the workflow, and click **Queue files**. **Queue** shows running steps, progress, waiting order and cancellation. **Workers** shows capabilities and lets you pause new assignments. **History** shows every attempt, validation errors and output paths. Failed and cancelled jobs can be retried.
4. Find accepted files in `data/staging/results/job-<id>-attempt-<id>/`. Nothing is written to media during scanning or job execution. To automate future work, enable **Run automatically on scan** on a workflow and set a scan interval in **Settings**. `0` disables periodic scans.

### Build a media policy

In **Workflows**, select a node to edit it. Add a branch to split on source metadata, for example `media.dynamicRange` equals `HDR10` or `media.width` is at least a threshold. All predicates must match to take **Yes**. Missing fields take **No**. Both lanes continue at the join. Rescan existing libraries to populate dynamic range and reported bitrate where available.

Build a media workflow by adding settings nodes **before** **Mux & publish**. Each node sets one part of the policy until another node of the same kind replaces it. A mux with no settings copies the streams into MKV. Settings don't write intermediate files. Put one mux after a join for shared packaging, or separate outputs in each lane. A file output can use an earlier file on its own path, not a sibling lane. A route with no published output skips the file.

- **Sampling**: choose a start and duration in seconds to test a representative scene. The cut starts on a keyframe and timing is approximate. A positive duration produces only an excerpt, never a replacement. Use multiple sample and mux pairs with different output IDs for multiple scenes. Set duration to zero to return to full files.

- **Video**: add ordered width or height profiles and a final catch-all. The first match wins. Copy, or choose SVT-AV1, H.264 or HEVC with per-profile encoder settings. List codecs to bypass regardless of resolution.
- **HDR**: opt into HDR10 encoding with a 10-bit SVT-AV1 profile for supported static PQ, limited-range BT.2020 material. Conduit checks the color signalling and static mastering and content-light metadata. Unsupported HDR is copied rather than tone mapped. Dolby Vision has separate copy/reject handling and is never intentionally converted to plain HDR10.
- **Adaptive CRF**: require smaller video and enable a positive SSIM minimum. If an oversized trial passes quality checks, increase CRF and try again from the original. Stop at the first smaller passing video, a quality failure, the retry limit or the CRF ceiling. Retries cost another encode but use the same worker attempt. Queue shows the current trial and History records the last step.
- **Acceptance**: optionally require a smaller **video track**, not a smaller container. Set minimum mean and worst-frame SSIM independently (zero disables each). This compares every decoded frame, so it costs time and does not guarantee perceptual transparency. Choose whether a rejected trial keeps the source video with your other track edits or fails the job. Encoder errors still fail.
- **Audio and subtitles**: keep all or filter by language. Configure original-language protection, commentary, unknown languages, forced subtitles and additional stereo mixes. Without reliable original-language information, native protection retains uncertain audio. Override the original languages for a known title or library; the first or default track is not proof. A filter that would remove every audio track fails safely.
- **Container**: choose MKV or MP4, chapters, secondary video and attachments. MKV supports more track types. MP4 cannot carry arbitrary attachments and needs compatible audio and text subtitles. Unsupported combinations fail rather than silently dropping requested tracks.

Saving creates a new version; existing jobs retain their settings. Older render steps open as individual settings nodes. A worker needs the capabilities for the chosen branch, including every encoder in its active profile list. The server independently checks the staged result against the original or regenerates the requested sample. Mux results are staging-only. CPU and memory limits belong to the worker deployment, not the workflow. Encoder parallelism is not a hard memory limit.

### Storage and access

Compose reads overrides from the environment or a local `.env`. Paths refer to the Docker host. Keep these directories disjoint and keep SQLite on a local disk. Mount the same content under the same relative paths on every host.

| Compose variable | Default on host | Container access |
| --- | --- | --- |
| `MEDIA_PATH` | `./data/media` | `/media`, read-only for workers and by default the server |
| `STAGING_PATH` | `./data/staging` | Server `/staging` read/write; workers only `/staging/incoming` on that same filesystem |
| `CONFIG_PATH` | `./data/config` | Server only, `/config/conduit.db` and SQLite WAL |
| `AUTH_PATH` | `./data/auth` | Server creates `worker-token`; worker reads it under `/run/conduit` |
| Worker scratch | Private anonymous Docker volume | `/cache`, one per container, not a shared path |

The containers drop Linux capabilities and have read-only root filesystems. With the default `CONDUIT_USER=0:0`, let Docker create the writable bind directories. For an unprivileged host user, **before first start** create `data/{auth,config,staging/incoming,media}` as that user and set `CONDUIT_USER=1000:1000` (substitute the actual UID:GID). Ensure that user can read media and write the other directories. For SELinux-enabled Docker hosts, assign suitable container access labels to the dedicated mounts. Do not relabel a whole home directory. Size the cache for all intermediates in a job and staging for retained results. Remove unneeded anonymous scratch volumes with `docker compose down -v` when stopping this stack.

`BIND_ADDRESS` and `PORT` default to `127.0.0.1` and `8080`. **The administrative API and console do not implement user login.** Keep them on a trusted machine; use an authenticated TLS reverse proxy or VPN for remote access. Forward `/api/events` without buffering. Workers use a separate bearer credential; do not expose it to browsers. To rotate the generated token, stop all workers and the server, replace `AUTH_PATH/worker-token` with a private random value, then start the services again.

### Additional workers

`docker compose up -d --scale worker=2` adds a worker on the same host. Leave `WORKER_ID` unset when scaling so each hostname is distinct. Set a unique stable `WORKER_ID` and optional `WORKER_NAME` per independent deployment if you want identity and pause state to survive a container recreation. Each worker runs one attempt at a time. A worker needs only the shared input path, the shared incoming directory, the credential and outbound HTTP access to the server.

```sh
docker run --rm --read-only --cap-drop ALL \
  -e SERVER_URL=https://conduit.internal -e WORKER_ID=render-02 \
  -e WORKER_TOKEN_FILE=/run/secrets/worker-token \
  -v /srv/conduit/worker-token:/run/secrets/worker-token:ro \
  -v /srv/media:/media:ro -v /srv/staging/incoming:/staging/incoming \
  -v render-02-cache:/cache daflamingfox/conduit-worker:latest
```

The server builds separately with `docker build -f Dockerfile.server -t conduit-server:local .`. Both binaries accept `WORKER_TOKEN` or `WORKER_TOKEN_FILE` (environment value takes precedence), `MEDIA_DIR` and `STAGING_DIR`. The server also accepts `CONFIG_DIR`, `LISTEN_ADDR` and `ENABLE_REPLACEMENT`. The worker accepts `SERVER_URL`, `WORKER_ID`, `WORKER_NAME` and `CACHE_DIR`.

## Safety and recovery

- A workflow is an ordered list of typed steps. Choose the source or a prior output for each input. Rules and step conditions are ANDed against namespaced source metadata. A skipped step also skips its dependents. Unpublished intermediates stay in the worker cache. No shell commands are accepted. File copy and Gzip work independently of media; FFprobe and FFmpeg handle self-contained video files. **Transcode video** encodes the first non-cover video stream, retains audio tracks (converting incompatible MP4 audio to AAC), and does **not** preserve subtitles, attachments or additional video streams. Choose **Media render** to control stream selection instead.
- Jobs pin their workflow version and file revision (size plus nanosecond modification time). Automatic scans and duplicate submissions cannot requeue the same combination. Saving a workflow creates a new version. Retry preserves earlier attempts; changed sources require a rescan. Do not modify media in place while processing, or restore an old timestamp after modifying a file.
- Workers renew a 20-second lease. Cancellation, expiry and re-registration fence old results. Abandoned jobs are reassigned up to **Maximum attempts**; processor or validation failures require manual retry. After shutdown or loss of a worker, allow a lease interval for reassignment. Each worker needs its own local cache directory; on startup it locks that directory and removes abandoned `.conduit-attempt-*` scratch folders. The server reclaims uploads belonging to closed attempts and never sweeps accepted results.
- Interrupted scans are marked in Libraries. Re-scan to reconcile missing files. Stop the server before copying the entire config directory for backup; keep staging and the database consistent when restoring. Run only one server against a database.
- Replacement is separate from processing. Only enable it after testing on disposable media: set **both** `ENABLE_REPLACEMENT=true` and `SERVER_MEDIA_MODE=rw` in `.env`, then `docker compose up -d`. The worker mount remains read-only. **History → Replace original** is offered only for eligible same-extension video outputs and requires confirmation. The server independently validates a temporary copy beside the source, requires unchanged input and no active jobs for that file, hard-links `.conduit-backup-<artifact-id>` in the same directory, then atomically renames the new file. The filesystem must support hard links and atomic rename. The original backup stays until the operator removes it. To restore, stop processing, move the backup back to the original path and rescan. `.conduit-` names are reserved and excluded from scans. Pending renames are reconciled at startup; promoted revisions do not enter automatic workflows again.

## Publish images

[Container images](https://github.com/DAflamingFOX/conduit/actions/workflows/images.yml) runs the frontend checks, Go vet and tests, then builds and starts the actual server and worker on native Linux amd64 and arm64 runners. Pull requests only build and test. The deployment tags are published after both platforms pass.

| Trigger | Docker Hub tags for each service |
| --- | --- |
| Push to `main` or **Run workflow** on `main` | `latest` for the current tip, `sha-<full-commit-sha>` |
| Push a version tag such as `v1.2.3` | `v1.2.3`, `sha-<full-commit-sha>`; does not move `latest` |

Publishing requires a Docker Hub account with push access to `conduit-server` and `conduit-worker`. Check both repositories are public for anonymous pulls. In **GitHub → Settings → Secrets and variables → Actions**, set repository variable `DOCKERHUB_NAMESPACE` to the Docker ID and secret `DOCKERHUB_TOKEN` to a [Docker personal access token](https://docs.docker.com/security/access-tokens/personal-access-tokens/) with repository read/write access. Do not use the account password or commit a token. Without the secret, Actions reports a warning and runs build checks only. After adding the secret, run the workflow on `main`. No registry credentials belong on the deployment host for public images.

The architecture-specific `sha-…-amd64` and `sha-…-arm64` tags are build inputs for the combined manifests. Use the shared tags above for deployment. Forks can set `DOCKERHUB_NAMESPACE` in the server's `.env` to match their publishing account.

## Develop and test

Linux with `/proc`, Go 1.26+, a C compiler for SQLite, Node 22.12+ with npm, FFmpeg and FFprobe (including libx264 and libx265 for media tests). Frontend assets are built **before** compiling the server.

```sh
make build                 # npm ci when needed, Vite build, bin/server and bin/worker
make check                 # Svelte/TypeScript checks and go vet
make test                  # Go tests including real media and HTTP worker integration
mkdir -p data/{media,auth,config,cache,staging}
export MEDIA_DIR="$PWD/data/media" STAGING_DIR="$PWD/data/staging"
export WORKER_TOKEN_FILE="$PWD/data/auth/worker-token"
CONFIG_DIR="$PWD/data/config" ./bin/server &
# Once /healthz is ready, from the same environment:
CACHE_DIR="$PWD/data/cache" ./bin/worker
```

For hot reload, `npm --prefix web run dev` proxies `/api` to the local server on port 8080. Do not run the native and Compose servers against the same database. SQLite migrations are sequential SQL files in `internal/store/migrations`, embedded and applied transactionally at startup using `PRAGMA user_version`.

[Architecture](docs/architecture.md) · [API](docs/api.md) · [Roadmap](docs/roadmap.md) · [License](LICENSE)
