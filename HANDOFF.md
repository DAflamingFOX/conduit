# Conduit handoff

**Next decision:** obtain operator playback acceptance for the restaged sample (or explicit acceptance of the reduced sample count) and full browser acceptance. The §7 supervised write sequence is complete; writes remain disabled and no further writes are authorized without a new explicit window. Native arm64 qualification is waived by the operator because no arm64 systems are available.

## Current candidate (`00d2e7e8…`, published)

Published digest pair from main-push workflow run `52574190937`:
- server `docker.io/daflamingfox/conduit-server@sha256:2cb8d155be7cf2e84dade2b2bab7c65c57b70d4171f021c153c51c1b893f589b`
- worker `docker.io/daflamingfox/conduit-worker@sha256:5019219749224f94fcbf0f41f0efeede6e914ce2e942222174a7388acdbf3c20`
- revision `00d2e7e8371b2e7f7db25a9ca634702988d75557` (fix commit `c4d07cc8c96de0ceacb1c3deec57b72189b4177a` plus handoff commits)

Verified: workflow checks, native amd64 and arm64 build/smoke, and `Publish verified image pair` all succeeded; raw index manifest SHA-256 equals each digest ref, platforms are exactly `linux/amd64` and `linux/arm64`, and OCI revision labels equal `00d2e7e…` on both roles. Post-publication amd64 digest-pair smoke lanes passed: prebuilt default, interactive, interactive-writable and upgrade/rollback with the schema-6 rehearsal previous pair and Compose file.

**Operator arm64 waiver (2026-12-29):** skip native arm64 tests/qualification because no arm64 systems are available; the published pair remains multiarch, and no amd64-only build change has been made.

Two defects found during authorized five-clip sample staging on the published `ff1d7d24…` pair were fixed:

- Copied bitmap subtitles such as HDMV PGS have no FFprobe packet duration. Same-codec copies now accept absent durations on both sides when packet payloads and video-relative starts match; subtitle conversions still require positive durations and timing equality.
- Measured attachment tracks legitimately carry an empty codec. Review-evidence mapping validation now permits empty codec fields for attachments only, while retaining nonempty codec checks for video, audio and subtitle tracks.

Verified locally on Linux/amd64 with Go 1.26, FFmpeg and CGO enabled:

- `make check test build` passed (embedded console, Svelte check, `go vet`, Go tests and binary build).
- `go test -race -count=1 ./...` passed with no skipped tests.
- Focused processor and store race tests passed, including new regression cases for copied PGS-style cues without durations and attachment evidence mapping.
- Temporary non-committed probes confirmed the actual rejected PGS output now validates and the actual multi-attachment server report produces prepared review evidence; `bash -n scripts/smoke-compose.sh` passed.
- Local packaged lanes passed on new local images `conduit-server:local` (`fb35ab372548…`) and `conduit-worker:local` (`0703a7537027…`): default smoke build/run, prebuilt `--interactive`, prebuilt `--interactive-writable`, and prebuilt `--upgrade` using the schema-6 rehearsal pair and matching previous Compose file. Each lane passed its server/report/restart/compare assertions and cleaned up its containers, networks and private fixture.
- Real-browser smoke on the new local candidate passed in managed Chromium via the single-use bootstrap URL: console connected at 1360×920 and 390×844 with no horizontal overflow, Review showed 5 pending with replacement disabled, History showed 5 successes, and post-logout reload returned 401 with private UI removed. Full browser acceptance (client deadline virtual time, playback/seek/download flows, media failure paths and writable install/restore) was not rerun.

Requalified on the published `00d2e7e…` digest pair in an isolated two-host environment:
- §4 requalification passed: fresh generated fixtures; transport/auth and header replacement; marker failures with persisted holds/resume; scan/analysis/queued batch overlap; copy/mix validation; compare/frames/HEAD/range/throttled download/aborted retry; upload regression tests; credential issue/rotate/revoke fencing and reconnect; clean server restart persistence; reviewed writable install and restore with independent hash/metadata verification; stopped-state recovery copy; and capacity refusal with default safety restored. Fixture provisioning initially exposed an mtime mismatch from non-preserving per-host copies; POSIX tar preserving nanoseconds fixed it and retries passed. §4 resources were removed afterward.
- §6 restaging passed on a fresh empty read-only instance with fresh credentials/DB/staging/cache: library baseline metadata/full SHA-256 unchanged; 15/15 scanned and analyzed (13 compliant, 2 tracks-classified); approved five-clip manual copy-only batch all succeeded (no failures/cancellations). The two defect classes are fixed: attachment-heavy clip and HDMV PGS clip both finalized `verified`; two HDR-warning clips remain conservatively `ineligible` with explicit warnings. Three pending replacements remained before the §7 sequence; replacement disabled; zero changes/reservations at restaging; both `/media` mounts read-only; staged hashes match reports; incoming only marker, validating/rejected empty, worker cache empty. The instance was later used for §7 and returned to read-only.
- §7 supervised write sequence completed on the real library: canary `tv-720p-stereo.mkv` install+restore, then two further one-at-a-time installs of `anime-1080p-dual.mkv` and `movie-2160p-surround.mkv` with fresh verified SQLite backups, independent originals, paired downloads, identical stream layouts, full decode/audio/subtitle checks and single confirmations. Canary restored to exact original hash/metadata and its original `unconfined_u` xattr label. Anime and movie are installed to their verified outputs; retained backups `.conduit-swap-3`/`.conduit-swap-4` hold exact originals; labels for their live/backup pairs remain `system_u:object_r:container_file_t:s0` per explicit authorization (original unconfined_u labels recorded privately). Retained `.conduit-swap-1` holds canary staged output. Writes disabled again: server/worker `/media` read-only, replacement disabled, no holds, 15 originals match expected post-install hashes/metadata, changes total 4, pending replacements 0.

Not rerun on this candidate commit: full real-browser acceptance and full-title operator playback/track/HDR acceptance on the restaged five clips (automated decode/track/audio/subtitle checks passed for the canary and both further installs). Native arm64 post-publication digest smoke is waived by the operator. Evidence from `ff1d7d24…` cannot be carried to this changed build.

## Prior verified checkpoint (`ff1d7d24…`)

- Release candidate `ff1d7d24b77d33c54ebd14f4b8e2b188c289eed2` was committed, reviewed via PR #1, merged/fast-forwarded to `main`, and published by a successful main-push workflow. The verified digest pair and OCI revision labels matched that SHA on both amd64 and arm64 manifests. amd64 prebuilt default, interactive, interactive-writable and upgrade/rollback lanes passed locally with the v6 rehearsal previous pair; native arm64 post-publication digest smoke and verification against a previous published artifact remained open.
- Isolated two-host rehearsal on split server/worker hosts passed generated-fixture transport/auth, marker and capacity failures/restores, queue/validation overlap, concurrent compare/media ranges, upload regression, credential rotation/revocation fencing, restart persistence, writable install/restore, stopped-state backup recovery, browser checks through the HTTPS proxy, and a disposable 2,097,152-frame load harness. All rehearsal resources were removed afterward.
- Authorized read-only library index/analysis on the published pair indexed 15 generated test clips (330,433,574 bytes), matched host and second-host metadata/hashes before and after, and found zero writes/jobs/reservations. Analysis completed 15/15 with 13 compliant, 2 tracks-classified copy-only items, four protected-video preserves, and no `other`/blocked/ineligible classes.
- Authorized five-clip staging on the published pair succeeded four jobs and failed one: PGS subtitle timing validation rejected a copied HDMV PGS stream (`stream 10 after 0 cues`), and the newly added review-evidence mapping rejected attachment tracks with empty codecs. These are fixed in the current candidate. Two other artifacts remain conservatively `ineligible` because of HDR warnings (Dolby Vision dynamic/ambiguous metadata; protected frame metadata not independently verified); one artifact was `verified` and pending only because replacement was disabled. Staged outputs and the rejected attempt were retained; the library baseline remained unchanged. Playback was not accepted because the gate stopped on the two defects.
- The five-clip sample was a reduced sample (5 of 15 indexed clips, below the 20-title full-playback threshold); explicit operator acceptance of the reduced count is required before any writable qualification.

## Boundaries and next gates

1. §7 supervised installs are complete; retain originals/backups throughout retention, keep automatic purge off, and do not write again without a new explicit per-file window.
2. Obtain operator full-title playback/track/HDR/time acceptance for the five restaged clips, and explicit operator acceptance of the reduced sample count (5 of 15, below the 20-title threshold).
3. Native arm64 post-publication digest pull/smoke is waived by the operator (no arm64 systems); CI native arm64 build/smoke passed pre-publication only. No amd64-only workflow/build change has been made.
4. Full browser acceptance on the new build (client deadline virtual time, playback/seek/download paths, media failure paths and writable install/restore) remains to be rerun.
5. No automatic scans, automatic workflows or automatic purge are authorized. Any later write requires explicit per-file authorization, maintenance window, independent backup verification and exclusive-writer arrangement.

## Regression worth preserving

The first distributed trial failed with `substituted upload`. A pre-open stat can precede NFS write-delegation recall. [Upload inventory](internal/server/uploads.go) pins a regular file, opens it for reading and records metadata after recall. [The regression test](internal/server/uploads_test.go) exercises a real Linux write lease and rejects a different inode even with identical bytes and timestamps. Do not replace this with a delay or a size-only comparison.

Follow the [operator gates](docs/roadmap.md#before-considering-a-real-library) for sampling, complete-title staging, human playback acceptance and any later writable trial. This document is not authorization to access a real library or publish images.
