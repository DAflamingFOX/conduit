# Production qualification

**Status: complete (2026-12-29).** Conduit `v1.0.0` is qualified for supervised read-only operation on Linux/amd64 and is running with writes disabled, manual workflows only, automatic scans/purge off, and retained originals/backups. This record summarizes the verified release and its boundaries; ongoing operating guidance is in [Operating Conduit](operations.md) and [Deploying Conduit](deployment.md).

## Release record

Stable Docker Hub tags `v1.0.0` resolve to the qualified image pair:

- Server: `docker.io/daflamingfox/conduit-server@sha256:2cb8d155be7cf2e84dade2b2bab7c65c57b70d4171f021c153c51c1b893f589b`
- Worker: `docker.io/daflamingfox/conduit-worker@sha256:5019219749224f94fcbf0f41f0efeede6e914ce2e942222174a7388acdbf3c20`
- Qualified source revision: `00d2e7e8371b2e7f7db25a9ca634702988d75557`

The published manifests contain exactly `linux/amd64` and `linux/arm64`, raw manifest SHA-256 digests match the references, and OCI revision labels match the source revision. The stable tags were promoted from the verified main-push artifact by manual workflow dispatch.

## Verified gates

- `make check test build` and `go test -race -count=1 ./...` passed; the generated packaged Compose lanes passed: default, prebuilt interactive read-only, prebuilt interactive-writable, and prebuilt upgrade/rollback with a schema-6 rehearsal previous pair and matching Compose file.
- Full browser acceptance passed on the published digest pair at 1360×920 and 390×844 using real Chromium interactions: inbox/search/layout, comparison quality and frame pagination, seeking, synchronized playback, fallback downloads, History/deep links, stale-session teardown, client deadline expiry, writable attestation/removal acknowledgment, single install, batch restore, and logout during playback and an unsubmitted confirmation dialog. No mutation occurred on cancellation, expiry, or logout.
- An isolated two-host requalification passed transport/authentication and header replacement, marker safety holds and resume, scan/analysis/queued-batch overlap, compare/frames/range/throttled-download/cancellation checks, upload regressions, worker credential rotation/revocation fencing, restart persistence, reviewed install/restore, stopped-state recovery, capacity refusal, and a disposable maximum-review-manifest load check.
- Read-only library indexing and analysis were verified with unchanged source metadata and full sample hashes. A representative copy-only batch was staged and reviewed; an operator-accepted reduced sample was used for the five-clip live validation. One reviewed install/restore canary and two further supervised installs were verified by independent SHA-256 and metadata checks, with originals retained and writes disabled afterward.
- An independent stopped-state recovery restored the qualified change ledger, history, worker credential binding, admission health, and live/backup hashes and permissions in an isolated environment.

## Defects fixed during qualification

- Copied bitmap subtitles such as HDMV PGS have no FFprobe packet duration. Same-codec copies now accept absent durations on both sides when packet payloads and video-relative starts match; subtitle conversions still require positive durations and timing equality.
- Measured attachment tracks legitimately carry an empty codec. Review-evidence mapping validation now permits empty codec fields for attachments only, while retaining nonempty codec checks for video, audio, and subtitle tracks.

Both fixes have regression tests in `internal/processors/fidelity_test.go` and `internal/store/review_evidence_test.go`.

## Known boundaries

- Native arm64 post-publication digest-pair smoke was waived by the operator because no arm64 systems were available. CI native arm64 build/smoke passed before publication and the multiarch manifest/labels remain verified; no amd64-only build change was made.
- Production replacement remains disabled, automatic scans and workflows are off, and automatic backup purge is off. Any future write window, backup retirement, or upgrade requires new explicit authorization, a maintenance window, an independent verified backup, and exclusive-writer confirmation.
- The five-clip sample below the full 20-title staging target was explicitly accepted by the operator for `v1.0.0`. Larger or new libraries should follow the qualification and sampling guidance in [Operating Conduit](operations.md) and [Deployment](deployment.md).
- Keep retained originals/backups through their configured retention period. Do not purge backups or remove ambiguous change evidence to make a test or operation pass.

## Recovery regression worth preserving

A distributed trial once failed with `substituted upload`: a pre-open stat can precede an NFS write-delegation recall. [Upload inventory](../internal/server/uploads.go) pins a regular file, opens it for reading, and records metadata after recall. [The regression test](../internal/server/uploads_test.go) exercises a real Linux write lease and rejects a different inode even with identical bytes and timestamps. Do not replace this with a delay or a size-only comparison.
