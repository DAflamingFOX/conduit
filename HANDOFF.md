# Conduit handoff

**Next decision:** obtain explicit operator approval for a separate, read-only library pilot. The isolated technical trial passed. No real library has been indexed or processed as part of this work, and no production cutover or playback acceptance has been performed.

## Last verified checkpoint

[Revision `dcdc0765e893`](https://github.com/DAflamingFOX/conduit/commit/dcdc0765e893e4639b08c634ba6878bfc26de551) · [Native CI and paired image manifest](https://github.com/DAflamingFOX/conduit/actions/runs/52443065575)

- Build, console checks, Go race tests and disposable Compose smoke passed. Both linux/amd64 and linux/arm64 image revisions were verified. This is a tested SHA pair, not a stable promotion. Recheck the manifest and digests before any authorized deployment.
- An isolated two-host trial analyzed 15 test clips without creating jobs or staged media. Only two reviewed clips were queued. Both passed server validation, independent audio/subtitle packet comparisons and restart persistence checks.
- The 1080p encode retried once within the same attempt. The 4K encode retained HDR10 signaling. Both reduced video payload and added stereo while retaining surround. Whole-file size can grow despite smaller video.
- Trial containers and transport secrets were removed, the trial worker key was revoked, and private evidence and staged results were retained. Input hashes and live service identities, workflow and history were unchanged.

## Regression worth preserving

The first distributed trial failed with `substituted upload`. A pre-open stat can precede NFS write-delegation recall. [Upload inventory](internal/server/uploads.go) now pins a regular file, opens it for reading and records metadata after recall. [The regression test](internal/server/uploads_test.go) exercises a real Linux write lease and rejects a different inode even with identical bytes and timestamps. Do not replace this with a delay or a size-only comparison.

## Next authorized work

Until explicitly approved, limit preparation to design and disposable local tests. The first pilot should use a separate database and staging root, authenticated proxy, verified recovery and storage markers, read-only media mounts on both hosts, and manual workflows. Leave scheduling, replacement and automatic purge off. Index and analyze first; review uncertain tracks, proposed removals and capacity before requesting permission to encode.

Follow the [operator gates](docs/roadmap.md#before-considering-a-real-library) for sampling, complete-title staging, human playback acceptance and any later writable trial. Do not repoint an existing library or treat this document as permission to access one.
