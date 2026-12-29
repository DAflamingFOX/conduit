# Conduit handoff

**Next decision:** authorize a commit/PR for the reviewed working tree, then separately authorize publication of the exact digest pair. No commit, PR, push, tag, publication, deployment or real-library access has been performed from this uncommitted tree. Migration 007 adds review evidence and rejects old unused install tokens.

## Release-gap implementation and packaged rehearsal

Uncommitted working tree on `main` at `b939765401533b9f5ada86fa2b7bdb5032260f77` (prior comparison gate plus evidence integrity binding, write blockers, playback/expiry guards, restart-recovery tests and extended smoke modes). Local integrated gates passed with Go 1.26.12, FFmpeg and Chromium 159 on linux/amd64:

- `make check test build` and full `go test -race -count=1 -v ./...` passed with no skipped tests; focused race command in the plan passed; `bash -n scripts/smoke-compose.sh` passed.
- Disposable Compose default lane, prebuilt interactive read-only and writable lanes, and schema-6→7 upgrade/rollback lane passed using locally built v6 rehearsal images from `dcdc0765e893`; exact rollback tree hashes/metadata, backup, legacy-review rejection and restored schema matched.
- Chromium desktop (1360×920) and phone (390×844) checks passed: measured dips pagination/seek/replay/sync/buffering pause, copied-video and unsupported-video labeling, audio-only download/local-playback guidance, hash-verified downloads, real stale-file `409` teardown, comparison and final-review client deadlines via stepped virtual time, canceled preview with no mutation, single-file install and batch restore with backup hashes, rescan suppression, dropped-response ledger reconciliation, and logout during playback and an open dialog with 401s and no reconnect over the fallback interval.

Recorded boundaries before publication or a real library: the local unprivileged rehearsal could not preserve SELinux `security.selinux` labels across offline copies (only labels were excluded from copy manifests; modes, owners, times, ACLs, other xattrs and hashes were verified), so a production offline backup must preserve labels as root or with equivalent tooling. Chromium 159 does not decode HEVC or AC-3; those cases were reviewed through verified download fallback and local FFmpeg decode, and the installed MKV was checked with FFprobe/FFmpeg rather than native Chromium MKV playback. Only linux/amd64 was exercised locally; native arm64 and the published digest pair remain unverified until CI and authorized §3 steps.

## Prior verified image checkpoint

[Revision `dcdc0765e893`](https://github.com/DAflamingFOX/conduit/commit/dcdc0765e893e4639b08c634ba6878bfc26de551) · [Native CI and paired image manifest](https://github.com/DAflamingFOX/conduit/actions/runs/52443065575)

- Build, console checks, Go race tests and disposable Compose smoke passed. Both linux/amd64 and linux/arm64 image revisions were verified. This is a tested SHA pair, not a stable promotion. Recheck the manifest and digests before any authorized deployment.
- An isolated two-host trial analyzed 15 test clips without creating jobs or staged media. Only two reviewed clips were queued. Both passed server validation, independent audio/subtitle packet comparisons and restart persistence checks.
- The 1080p encode retried once within the same attempt. The 4K encode retained HDR10 signaling. Both reduced video payload and added stereo while retaining surround. Whole-file size can grow despite smaller video.
- Trial containers and transport secrets were removed, the trial worker key was revoked, and private evidence and staged results were retained. Input hashes and live service identities, workflow and history were unchanged.

## Regression worth preserving

The first distributed trial failed with `substituted upload`. A pre-open stat can precede NFS write-delegation recall. [Upload inventory](internal/server/uploads.go) now pins a regular file, opens it for reading and records metadata after recall. [The regression test](internal/server/uploads_test.go) exercises a real Linux write lease and rejects a different inode even with identical bytes and timestamps. Do not replace this with a delay or a size-only comparison.

## Next authorized work

Step 3 requires explicit scope for the candidate commit and PR and, separately, authorization naming the reviewed commit and Docker Hub destination before a main push publishes images. Step 4 and later require separate authorization naming test hosts, isolated networks, temporary mounts, the exact digest pair, and then library paths and maintenance windows. Until then, keep changes local; do not republish or repoint an existing installation. The prior `dcdc0765e893` checkpoint remains only code/migration rehearsal evidence, not a verified current-tree release.

Follow the [operator gates](docs/roadmap.md#before-considering-a-real-library) for sampling, complete-title staging, human playback acceptance and any later writable trial. Do not repoint an existing library or treat this document as permission to access one.
