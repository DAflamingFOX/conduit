# Conduit

A local-first job queue for shared files. A Go server indexes libraries, serves a Svelte 5 console and keeps jobs and validation reports in SQLite. Outbound Go workers run file operations and FFmpeg. **Original media is read-only by default.** Conduit needs no cloud account. Administration requires an authenticating reverse proxy; there is no Conduit password or anonymous console.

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

**Prebuilt pair:** use `conduit-images.json` from a successful [image workflow](https://github.com/DAflamingFOX/conduit/actions/workflows/images.yml) for the intended revision. Verify the revision, both image digests, platforms and OCI revision labels. Set `SERVER_IMAGE` and `WORKER_IMAGE` to its `server` and `worker` digest-qualified references. These override `CONDUIT_TAG` (shared `sha-<full-commit-sha>` or a published `vMAJOR.MINOR.PATCH`; fallback `local`, not `latest`). Do not mix revisions or rely on automatic updates.

```sh
docker compose -f compose.yaml up -d --pull always --no-build --wait
```

**Source checkout:** with the same configuration, `docker compose up --build -d --wait` also loads `compose.override.yaml`, building `conduit-server:local` and `conduit-worker:local`. Use `-f compose.yaml` explicitly to avoid the override when running prebuilt images. See [upgrades](#upgrade-and-rollback) before changing an existing installation.

### Authenticate the console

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

### Analyze and stage a file

1. **Libraries**: add `.` for the media mount or a relative subdirectory, then scan. Library roots cannot overlap. Directory symlinks are not followed. Keep periodic scans off and workflows manual while evaluating.
2. **Workflows**: save a policy with settings followed by **Mux & publish**. For example, add stereo mixes to surround tracks while copying video to MKV. The simpler **Transcode video** processor is staging-only and does not preserve every stream.
3. **Analysis**: choose the scanned library and saved version. This reads indexed files and probes streams locally; it does not scan, encode, create samples, queue jobs or touch staging. Inspect the selected branch, capabilities, worker matches, proposed streams and reasons. Samples are provisional; HDR can require full-frame checks. `Other` is not proof of compliance. Estimates cover only comparable history (at least three distinct successful full files, same workflow version, codec, dynamic range and height tier). Time assumes one worker; savings can be negative. Unknown is not zero.
4. Review removals and uncertain languages. Where offered, protect additional source audio/subtitle indices or specify native languages for this file only. Corrections reset review; they cannot force a drop or relabel a track. Exclude doubtful files. Acknowledge flagged rows, select up to 100 eligible files across pages and confirm the selection. A stale row rejects the whole submission. After a rescan, workflow change or interruption, run analysis again. **Queueing is never permission to install.**
5. **Queue** shows progress and waiting order; **Workers** shows capabilities, capacity and pauses. **History** separates worker trials and sampled memory from server checks. Inspect track changes, timing, decode, quality, size, fallback, digests and eligibility. Missing or historical evidence is not a pass. Accepted files are under `data/staging/results/job-<id>-attempt-<id>/`. Verify playback separately; these checks cannot prove lip sync or perceptual transparency.

Direct manual queueing remains available. Opt-in automatic scan rules skip proven no-op renders and managed installed/restored revisions. Neither path installs results.

### Build a media policy

In **Workflows**, select a node to edit it. Add a branch to split on source metadata, for example `media.dynamicRange` equals `HDR10` or `media.width` is at least a threshold. All predicates must match to take **Yes**. Missing fields take **No**. Both lanes continue at the join. Rescan existing libraries to populate dynamic range and reported bitrate where available.

Build a media workflow by adding settings nodes **before** **Mux & publish**. Each node sets one part of the policy until another node of the same kind replaces it. A mux with no settings copies the streams into MKV. Settings don't write intermediate files. Put one mux after a join for shared packaging, or separate outputs in each lane. A file output can use an earlier file on its own path, not a sibling lane. A route with no published output skips the file.

- **Sampling**: choose a start and duration in seconds to test a representative scene. The cut starts on a keyframe and timing is approximate. A positive duration produces only an excerpt, never a replacement. Use multiple sample and mux pairs with different output IDs for multiple scenes. Set duration to zero to return to full files.

- **Video**: add ordered width or height profiles and a final catch-all. The first match wins. Copy, or choose SVT-AV1, H.264 or HEVC with per-profile encoder settings. List codecs to bypass regardless of resolution.
- **HDR**: opt into HDR10 encoding with a 10-bit SVT-AV1 profile for supported static PQ, limited-range BT.2020 material. Conduit checks the color signalling and static mastering and content-light metadata. Unsupported HDR is copied rather than tone mapped. Dolby Vision has separate copy/reject handling and is never intentionally converted to plain HDR10.
- **Adaptive CRF**: require smaller video and enable a positive SSIM minimum. If an oversized trial passes quality checks, increase CRF and try again from the original. Stop at the first smaller passing video, a quality failure, the retry limit or the CRF ceiling. Trials cost another encode but stay within one attempt.
- **Acceptance**: require a smaller **video track**, not a smaller container, when adding stereo audio. Set minimum mean, worst-frame, first-percentile and worst-scene mean SSIM independently (zero disables each). Scene scoring requires `scdet` on worker and server. Choose whether a rejected trial keeps the source video with your other track edits or fails the job. Encoder errors still fail.
- **Audio and subtitles**: keep all or filter by language. Configure original-language protection, commentary, unknown languages, forced subtitles and additional stereo mixes. Without reliable original-language information, native protection retains uncertain audio. Override the original languages for a known title or library; the first or default track is not proof. A filter that would remove every audio track fails safely.
- **Container**: choose MKV or MP4, chapters, secondary video and attachments. MKV supports more track types. MP4 cannot carry arbitrary attachments and needs compatible audio and text subtitles. Unsupported combinations fail rather than silently dropping requested tracks.

Saving creates a new version; existing jobs retain their settings. Older render steps open as individual settings nodes. New presets protect forced subtitles and lossless sources; check older saved settings explicitly. A stereo tag alone is not evidence of a verified mix. A worker needs the capabilities for the chosen branch, including every encoder in its active profile list. The server independently checks the staged result against the original or regenerates the requested sample. CPU and memory limits belong to the worker deployment, not the workflow.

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

`BIND_ADDRESS` and `PORT` control backend publication. Without volume checks, use local staging only. For production, independently provision a small regular marker under media and another at `STAGING_PATH/incoming/.conduit-volume`. Set **all three** on server and workers: `MEDIA_CHECK_PATH` (relative to media), `MEDIA_CHECK_SHA256` and `STAGING_CHECK_SHA256` (hex digests of the respective files). Verify the mounts before recording the digests. Never create a missing marker to bypass a failed check. An immutable existing test file can serve as a canary on a read-only trial mount.

### Worker credentials

The server generates `AUTH_PATH/worker-token` on first boot if absent. `WORKER_TOKEN_FILE` (or explicit `WORKER_TOKEN`, which takes precedence) seeds **one** ID once, not a universal key. Compose binds `BOOTSTRAP_WORKER_ID` to `WORKER_ID` (default `worker-1`). Changing a file or restarting does not rotate a stored credential or reactivate a revoked one.

For each additional worker, issue a key in **Workers**, save the one-time value privately and mount only that worker's key read-only. Use a unique stable `WORKER_ID`, optional `WORKER_NAME`, a private `CACHE_DIR`, the same read-only media and writable staging **incoming** mounts, and `SERVER_URL` pointing to the private worker endpoint. Use the matching digest-pinned worker image. Never scale a service with a shared ID or credential. Rotation and revocation invalidate sessions, pause registered workers and cancel active work. Install the new key, restart that worker, verify registration, then deliberately resume and retry as appropriate.

## Safety and recovery

- A workflow is an ordered list of typed steps. Choose the source or a prior output for each input. Rules and step conditions are ANDed against namespaced source metadata. A skipped step also skips its dependents. Unpublished intermediates stay in the worker cache. No shell commands are accepted. File copy and Gzip work independently of media; FFprobe and FFmpeg handle self-contained video files. **Transcode video** encodes the first non-cover video stream, retains audio tracks (converting incompatible MP4 audio to AAC), and does **not** preserve subtitles, attachments or additional video streams. Choose **Media render** to control stream selection instead.
- Jobs pin their workflow version and file revision (size plus nanosecond modification time). Automatic scans and duplicate submissions cannot requeue the same combination. Saving a workflow creates a new version. Retry preserves earlier attempts; changed sources require a rescan. Do not modify media in place while processing, or restore an old timestamp after modifying a file.
- Workers renew a 20-second lease. Cancellation, expiry and re-registration fence old results. Abandoned jobs are reassigned up to **Maximum attempts**; processor or validation failures require manual retry. After shutdown or loss of a worker, allow a lease interval for reassignment. Each worker needs its own local cache directory; on startup it locks that directory and removes abandoned `.conduit-attempt-*` scratch folders. The server reclaims uploads belonging to closed attempts and never sweeps accepted results.
- Interrupted scans are marked in Libraries. Check mounts before rescanning. If an entire previously populated library disappears, confirm an empty scan only after independently verifying that it is genuinely empty.

### Capacity and holds

By default, keep 15% free on writable pools and at least 50 decimal GB free on worker cache (the greater floor applies). **Settings** controls these limits. On a small disposable instance only, explicitly lower the cache floor to 0 if necessary. Admission reserves estimated scratch and staging space, not forecast savings. Smaller jobs can pass a blocked job. Capacity can still change during work; budget overrun, stale readings or lost storage can stop processing.

Drain to finish active jobs without new assignments, scheduled scans or installations. Investigate persistent holds in safety events before resuming the affected scope. Defaults trip a worker after three consecutive processor failures/expiries, or immediately on confirmed OOM or storage loss. A workflow version trips after three consecutive validation rejections or 30% rejections in its last 20 validation decisions. Clearing a trip does not undo an operator pause. Rejected candidates are quarantined separately; eligible recorded failures expire after seven days by default. Successful outputs are not automatically retired.

### Reviewed changes

Leave replacement disabled. Before any writable deployment, prove recovery on disposable copies, test an independent backup and arrange exclusive access (stop importers and other writers). Use a local Linux filesystem supporting atomic exchange and directory sync. Only then configure verified markers, `ENABLE_REPLACEMENT=true` and `SERVER_MEDIA_MODE=rw` for the server. Workers remain read-only. Network media mounts, symlinks, hard-linked sources and unsupported metadata are not suitable for installation.

Open **Review** from the navigation or **History**. The pending count covers current full-length candidates from manual and automatic jobs, even when writes are disabled. Neither `verified` nor `review` means a person has approved the file. Workers keep processing the queue while results wait.

1. Compare the original and staged result. Check removals, new mixes, retained tracks, chapters, picture properties and file sizes. For re-encoded video, inspect the worst frame and every frame below 80% SSIM. Browser seeks are approximate. If a format or audio track does not play correctly, download **both** files and compare locally.
2. After reviewing the pair and measured changes, attest and choose **Approve and replace**. Check the path, backup consequences and hashes. Acknowledge any warnings and removals, then choose **Confirm replacement** within ten minutes. This applies to one file only. Leaving before confirmation keeps the original untouched. Opening, playing or downloading a result never approves it.
3. Check the committed change in **Changes & backups**. Use **History** separately to preview restore, purge or retirement. These actions cannot approve a replacement.

Only a current, independently validated, direct full-length same-extension render can qualify. Re-encoded video needs positive mean and worst-frame thresholds, passing quality and actual video shrink. An eligible older pair may take longer to open while the server regenerates missing comparison details. Samples, subtitle conversions, missing mandatory checks and ineligible outputs cannot be made eligible by acknowledgment.

The server rechecks each file and atomically exchanges a prepared sibling with the original, keeping the original beside the installed file. The default cap is ten installs per rolling 24 hours. **Batches are not atomic**: the first failure stops later files; earlier successful changes remain. Inspect **Changes & backups** after any interruption. Do not rename or delete hidden files. Resolve storage problems and request a batch recheck for `attention`; it cannot force an ambiguous change through.

Restore uses the untouched backup and unchanged installed file, in reverse commit order, retaining the displaced file. Purge irreversibly removes an eligible original backup and ends undo; the default minimum retention is 30 days and cannot be shortened retroactively. Automatic purge is a separate opt-in, off by default. Retire removes eligible staged bytes only, not media or reports. Neither restore nor retirement reopens the artifact for installation.

### Upgrade and rollback

1. Record current image references and configuration. Drain, wait for idle jobs, scans, analysis and changes, then stop workers and server. On older versions pause workers and disable scheduled scans first.
2. Make and verify a coordinated offline backup of the entire config directory, credentials, staging, media backup inventory and matching filesystem state. Keep the previous images. Do not rely on a live copy of `conduit.db`.
3. Before importing an older installation, explicitly bind the bootstrap credential to one existing worker ID (`WORKER_ID` in Compose, `BOOTSTRAP_WORKER_ID` on a standalone server). Resolve ambiguous identities before upgrading. Reissue separate keys to other workers. Provision admin authentication and mount checks.
4. Start the new pinned server first. Run one server per DB. Before a pending migration of an existing populated database the server takes a verified SQLite backup under `/config/backups/`; allow space for this. It is not a coordinated rollback copy. Check history, holds and outstanding changes, then start matching workers, verify identities and capabilities and resume deliberately.
5. To roll back, stay idle, stop both roles, restore **all matching offline state** including credentials and filesystem changes, and start the prior pair server first. Never run older binaries against a migrated database.

## Publish images

The image workflow checks code and exercises standalone Compose on native Linux amd64 and arm64. Pull requests do not publish. With Docker Hub publishing configured (`DOCKERHUB_NAMESPACE` repository variable and `DOCKERHUB_TOKEN` secret), main builds target `sha-<full-commit-sha>`. Platform-specific tags are build inputs, not deployment pins. Use only a verified pair from the `conduit-images` Actions artifact. A manual stable promotion on current main assigns a `vMAJOR.MINOR.PATCH` alias to the existing verified pair without rebuilding. A Git tag push does not publish a release. Neither path advances `latest`.

## Develop and test

Start with the [contributor guide](CONTRIBUTING.md) for setup and focused checks. Returning agents should read [AGENTS.md](AGENTS.md) and the [latest verified handoff](HANDOFF.md).

Linux with `/proc`, Go 1.26+, a C compiler for SQLite, Node 22.12+ with npm, FFmpeg and FFprobe (including libx264, libx265, libsvtav1, AAC, libopus, SSIM and scdet for media tests). Frontend assets are built **before** compiling the server. Use the fresh deployment setup above for the proxy key and allowed user.

```sh
make build                 # npm ci when needed, Vite build, bin/server and bin/worker
make check                 # Svelte/TypeScript checks and go vet
make test                  # Go tests including real media and HTTP worker integration
mkdir -p data/{media,auth,config,cache,staging/incoming}
export ADMIN_PROXY_TOKEN_FILE="$ADMIN_PROXY_TOKEN_PATH" BOOTSTRAP_WORKER_ID="$WORKER_ID"
export MEDIA_DIR="$PWD/data/media" STAGING_DIR="$PWD/data/staging"
export WORKER_TOKEN_FILE="$PWD/data/auth/worker-token"
CONFIG_DIR="$PWD/data/config" ./bin/server &
# Once /healthz is ready, from the same environment:
SERVER_URL=http://127.0.0.1:8080 CACHE_DIR="$PWD/data/cache" ./bin/worker
```

`bash scripts/smoke-compose.sh` exercises a disposable standalone stack (Compose v2, Bash, curl, jq, openssl, FFmpeg/FFprobe and sha256sum). Keep port 18649 free. For manual browser checks use `--interactive` or, only for disposable write tests, `--interactive-writable`. Do not run native and Compose servers against the same database.

[Architecture](docs/architecture.md) · [API](docs/api.md) · [Roadmap](docs/roadmap.md) · [License](LICENSE)
