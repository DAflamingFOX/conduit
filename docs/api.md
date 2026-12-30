# Local administration API

JSON, same-origin, base `/api`. Send only documented fields. Resource IDs are integers except worker, step and review identifiers. Timestamps are Unix **milliseconds**; zero means unset. Successful admin mutations return JSON (including `{}`). Expect 400 for invalid input, 404 for missing resources, 409 for stale or blocked actions and 422 for rejected validation. API errors use `{error:string}`.

Only `GET /healthz` is public. The [authenticating proxy](deployment.md#authenticate-the-console) supplies exactly one `X-Conduit-Proxy-Token` and one `X-Conduit-User` on every administrative request, including assets and SSE. Missing or incorrect credentials are denied (401), as are unauthorized actors and cross-origin mutations (403). Never put the proxy token in client code. On denial clear private state and stop automatic reconnects until the operator authenticates again. Worker POST routes use a different credential.

`GET /api/events` sends default SSE message events for invalidations. Refresh state on connection, reconnect and notification. Coalesce invalidations; the server closes streams within five minutes to recheck access on reconnect.

## Reads

- `GET /api/state` includes `libraries`, `workflows`, `workers`, active `jobs` (running first, then queued in priority order), `recent` (latest 8 terminal jobs), `settings`, `stats`, `safety`, `holds`, `attentionCount`, `pendingReplacements` (count), `defaultExtensions` and `analysisRevision`, `safetyRevision`, `changeRevision` for invalidating separate views. No lease secrets.
- `GET /api/files?libraryId=0&q=&page=1&limit=50` → `{items:File[],total:number}`. Zero or omitted library selects all; `q` filters path. Limit 1–200.
- `GET /api/history?q=&page=1&limit=50` → `{items:Job[],total:number}`. Searches terminal job paths; newest first. Includes attempts and artifacts. Optional repeated `status` values filter terminal outcomes (`succeeded`, `failed`, `cancelled`); any other value returns 400.

Types below use `string` unless stated. Metadata and configuration are string maps. Paged reads use `page` and `limit` and return `{items,total}`.

- `Library`: `id:number,name,path` (relative, `.` means `/media`), `fileCount:number,lastScan:number,scanning:boolean,error,extensions:string[]`. Only regular files whose lowercase extension (without the dot) is in the allowlist are scanned; the default covers probe-supported media containers and excludes sidecars, subtitles, images and text.
- `File`: `id:number,libraryId:number,path,size:number,modified:number,metadata`. Keys `file.ext` (lowercase with dot), `file.size` (bytes), `file.name`; video also has `media.videoCodec`, `media.width`, `media.height`, `media.duration` (seconds), `media.audioCodec`, `media.format` when available.
- `Condition`: `field,op,value`; all predicates must match. `op` is `eq`, `ne`, `contains`, `exists`, `gt`, `gte`, `lt` or `lte`. Missing fields do not match. Scans add `media.dynamicRange` (`SDR`, `HDR10`, `Dolby Vision`, `HLG`, `HDR`) and, when reported by the source, `media.videoBitrate` in bits/sec.
- `Workflow`: `id:number,version:number,name,libraryId:number` (0 = all), `automatic:boolean,rules:Condition[],steps:Step[]`.
- `Step`: `id,processor,input,config,when:Condition[],publish:boolean`. ID starts with a letter and contains up to 48 letters/digits/underscore/hyphen. `input` is `source` or an earlier step ID. Conditional branches whose input is skipped also skip. At least one step must publish. `file.copy`, `file.gzip`: config `{}`. `media.transcode`: `{codec:"libx264"|"libx265",crf:"23",preset:"medium",container:"mp4"|"mkv"}` (CRF 0–51; presets ultrafast, superfast, veryfast, faster, fast, medium, slow, slower, veryslow). `media.thumbnail`: `{}`. Use a `media.videoCodec exists` rule for video workflows.
- `Worker`: `id,name,capabilities:string[],hardware,lastSeen:number,online:boolean,paused:boolean,credential,measured:number,blocked,admission`. Credential status is `active`, `revoked` or `unassigned`; admission includes `cache`, `incoming`, `stage` capacities and `mediaHealthy`.
- `GET /api/workers/usage` → `{workerId:UsageSample[]}` with `UsageSample` `time:number,cpuPercent:number,memoryBytes:number`. Samples are server-timestamped heartbeats kept in memory for a rolling 60-second window (up to 240 per worker); a restart starts a new window. Workers report cgroup v2 quota-relative CPU and memory; older workers omit the field.
- `Job`: `id:number,fileId:number,path,workflowId:number,workflowName,version:number,status,progress:number` (0–1), `step,workerId,error,created:number,finished:number,attempts:Attempt[],artifacts:Artifact[]`. Status is `queued`, `running`, `succeeded`, `failed` or `cancelled`.
- `Attempt`: `id:number,workerId,status,started:number,finished:number,error`. Expired attempts have status `expired`.
- `Artifact`: `id:number,step,path,size:number,replaceable:boolean,replaced:boolean,retired:boolean,backupState,backupExpires:number`. Path is relative to `/staging`. A flag is not permission to install; always preview and confirm.
- `Settings`: `scanInterval:number` (minutes 0–10080, 0 disables periodic scans), `maxAttempts:number` (1–10, cap on automatic lease recovery), `replacementEnabled:boolean` (read-only deployment flag).
- `Stats`: `files:number,bytes:number,queued:number,running:number,succeeded:number,failed:number,cancelled:number,online:number,outputBytes:number`.

### Branches and settings nodes

`flow.branch` takes a nonempty `when`, `input:""`, `config:{}`, `publish:false` and `then` / `else` arrays of steps. Only one arm runs. Each arm can reference files produced earlier on its path, including enclosing lists. Files local to an arm cannot be referenced after the join. Settings do continue after the join. IDs must be unique throughout. A workflow supports 96 nodes, eight nested branches and up to 256 distinct settings paths.

Settings use `input:""`, `publish:false`, `when:[]`. Place them before `media.render`; each replaces the previous settings of that type on the selected path. In a graph the mux takes only container, attachments, chapters and extraVideo. Existing flat workflows can use the original combined config. Other keys are grouped as follows:

| Node | String config keys |
| --- | --- |
| `media.sample` | `sampleStart` (0–86400), `sampleDuration` (0–3600), seconds. Zero duration disables sampling. |
| `media.guard` | `skipCodecs`, `hdr` (`copy`, `reject`, `hdr10`), `dolbyVision` (`copy`, `reject`), `unsafeVideo`, `protectLossless` (enable for new policies; lossless re-encodes are staging-only) |
| `media.video` | `videoProfiles` |
| `media.size` | `smaller` |
| `media.quality` | `meanSSIM`, `worstSSIM`, `p01SSIM` (first percentile), `sceneSSIM` (worst scene mean, requires `filter:scdet`); each 0 (off) to 1 |
| `media.adaptive` | `adaptive` (default false), `crfStep` (1–8, default 2), `crfMax` (1–63, default 36), `crfRetries` (1–5, default 2). Requires `smaller` and a positive quality minimum when enabled. |
| `media.fallback` | `fallback` |
| `media.audio` | `audioMode`, `audioLanguages`, `keepNative`, `nativeLanguages`, `keepCommentary`, `keepUnknownAudio` |
| `media.stereo` | `stereoMix`, `mixCodec`, `mixBitrate` |
| `media.subtitles` | `subtitleMode`, `subtitleLanguages`, `keepUnknownSubtitles`, `keepForced` |

### `media.render`

Use `input:"source"`. Config is a string map, including `"true"` / `"false"` flags and stringified numbers. `{}` remuxes into MKV without filtering, stereo additions or video encoding. FFprobe reports `media.audioTracks` and `media.subtitleTracks` summaries where available. Settings:

- `container`: `mkv` or `mp4`. `chapters` and `extraVideo` default true. `attachments` defaults true for MKV, must be false for MP4.
- `videoProfiles`: JSON **string** containing up to 24 ordered objects. Empty array copies. Otherwise end with exactly one `{"field":"always",...}`. Earlier rows use `field` (`width` or `height`), `op` (`eq`, `gte`, `lte`) and integer `value`. Every row has `codec` (`copy`, `libsvtav1`, `libx264`, `libx265`). For encoders include string `preset`, integer `crf`, `gop` (0 automatic) and `depth` (8 or 10). SVT also requires integer `tune`, `grain`, `lookahead` (-1 automatic) and `parallelism` (0 automatic). No free-form FFmpeg arguments.
- `skipCodecs`: comma-separated FFprobe video codec names. `hdr`, `dolbyVision` and `unsafeVideo` default to `copy`. `hdr10` enables supported static HDR10 with 10-bit SVT-AV1. `smaller`: require fewer video packet bytes. `meanSSIM` and `worstSSIM`: 0 (off) to 1. `fallback`: `copy` (default) or `fail` on rejected video trials.
- `audioMode`: `all` or `languages` with `audioLanguages`. `keepNative`, `keepUnknownAudio`, `keepCommentary` default true. Optional `nativeLanguages` overrides original language detection. `stereoMix` enables extra two-channel tracks; `mixCodec` is `aac` or `libopus`, `mixBitrate` 64–512 kb/s (default 160).
- `subtitleMode`: `all`, `none` or `languages` with `subtitleLanguages`. `keepUnknownSubtitles` defaults true, `keepForced` false if omitted (new UI presets set it true). Language lists are comma-separated ISO codes.

For example, a video-only policy change with all tracks retained: `{"videoProfiles":"[{\"field\":\"width\",\"op\":\"lte\",\"value\":640,\"codec\":\"copy\"},{\"field\":\"always\",\"codec\":\"libx264\",\"preset\":\"medium\",\"crf\":22,\"gop\":0,\"depth\":8}]"}`.

## Analysis

After a successful scan, `POST /api/analyses` with `{libraryId,workflowId,version}` returns `{id}`. The server projects the selected branch without scanning or staging. Only one run can be active. `POST /api/analyses/{id}/cancel` takes `{}`. Interrupted and cancelled runs retain partial results.

- `GET /api/analyses?page=1&limit=50` lists runs. `GET /api/analyses/{id}` includes status, `processed`, `total`, source `bytes`, category and flag `totals`, and whether the snapshot is still `current`.
- `GET /api/analyses/{id}/items?category=&flag=&q=&page=1&limit=50` filters files. Append `/{fileId}` to the items path for operation details. Sample estimates are provisional. `other` is not proof of compliance.
- `PUT /api/analyses/{id}/items/{fileId}` takes `{excluded,reviewed,keepIndices,nativeLanguages}`. Corrections only protect additional tracks, use source stream indices and comma-separated ISO language codes, and clear review. They do not edit the workflow.
- `POST /api/analyses/{id}/queue` takes `{fileIds:[...]}` (1–100 distinct IDs in order) and returns `{jobIds:[...]}`. Only completed, current reports can queue. A blocked, excluded, duplicate, skipped, compliant, unacknowledged review or stale selection rejects the batch. Queueing never approves replacement.

Categories: `skipped`, `compliant`, `encode`, `tracks`, `remux`, `sample`, `other`, `blocked`. Flags: `protected`, `needsReview`, `provisional`, `duplicate`, `excluded`, `reviewed`, `queued`. Details include `operations`, worker matches, reasons, `correctable` and optional `cacheBudgetBytes` and `stageBudgetBytes`. The run's `estimate` has `covered` and optional `elapsedMs` and `savingsBytes`; these estimates are not admission budgets.

## Reports and changes

- `GET /api/jobs/{id}/report` returns job, file and workflow IDs, version, status, input bytes when known, `attempts` and `artifacts`. Attempts separate `worker` and `server` findings (`step,kind,status,reason,data?`), availability, failure classification, rejection state and optional sampled `peakMemoryBytes`. Artifacts include `sourceSHA256`, `outputSHA256`, `report`, lifecycle fields and `decision` (`verified`, `review`, `ineligible`, `unavailable`). Worker measurements never authorize installation.
- `GET /api/replacements?q=&page=1&limit=50` searches pending paths and workflows. Each item contains `artifactId,jobId,path,workflow,version,beforeBytes,afterBytes,finished,blocked`. Use the artifact ID below. A write blocker need not prevent reading.
- `POST /api/replacements/{id}/compare` `{}` verifies both files and returns `handle,expires,path,blocked,findings,quality,sourceOffset,resultOffset`. The handle is tied to the actor and checked pair, not a credential or approval. Recompare on expiry (six hours), eviction, restart or stale evidence. Only two verifications can run concurrently, one per artifact.
- `GET /api/replacements/{id}/{handle}/frames?page=1&limit=50` returns all frames strictly below 0.80 SSIM in source order, paged as `{items,total}`. A frame is `{ordinal,time,score}` (zero-based, seconds from first video presentation, fractional SSIM). Add the corresponding offset to seek each player. `quality` contains `version,digest,count,copied,mean,worst`; `worst` is the earliest minimum frame. Ignore scores when `copied` is true.
- `GET` or `HEAD /api/replacements/{id}/{handle}/source` and `/api/replacements/{id}/{handle}/result` serve the checked files with byte ranges; append `?download=1` for attachment. Proxy authentication is required for every request. No client paths, transcoding or cache.
- `POST /api/replacements/{id}/preview` `{handle,attested:true}` only after comparing both files and measured changes, including local playback. Consumes the comparison and returns `{reviewId,expires,items}` for one installation. The single-use ten-minute confirmation period starts here.
- `POST /api/changes/preview` `{action,artifactIds}` → `{reviewId,expires,items}`. Only `restore`, `purge` or `retire` and 1–100 distinct IDs, one per file. Inspect `blocked`, `warnings`, `removed`, paths, workflow versions, hash pairs, sizes and backup state. The review is bound to the authenticated actor and observed selection for ten minutes.
- `POST /api/changes` `{reviewId,acknowledgedArtifactIds}` → `{id}` starts a background batch. Send exactly the IDs with warnings or removals, `[]` if none. No blocked items, reuse or stale approvals. Changes run serially, restores in reverse commit order. A failure stops subsequent items but does not undo prior commits.
- `GET /api/changes?workflowId=&version=&analysisId=&state=&page=1&limit=50` lists individual changes. `GET /api/changes/{id}` returns a batch with `actor,action,state,items`. `POST /api/changes/{id}/recheck` `{}` requests reconciliation of that batch, not a forced unlock.
- `GET /api/changes/purge-preview?backupDays=30` → `{count,cutoff}`. This does not delete anything. Purge removes eligible expired original backups; retire removes eligible staged bytes only.

## Safety

`GET /api/safety` returns the policy below plus `media`, `stage`, `markers` (boolean) and `holds`. Capacities have `available` and `total` bytes, `healthy`, `reason` and `pool`. `PUT /api/safety` requires exactly the complete policy, **not** the full GET response. Defaults:

```json
{
  "freePercent": 15, "cacheFloorGB": 50, "failureLimit": 3,
  "rejectionPercent": 30, "failedRetentionDays": 7,
  "dailyReplacements": 10, "backupDays": 30, "autoPurgeBackups": false
}
```

Ranges in order: 1–90%, 0–10000 decimal GB, 1–20 failures, 1–100% over 20 validation decisions, 1–365 days, 1–1000 installs per rolling 24 hours, 1–3650 days. Automatic backup deletion requires explicit opt-in and replacement readiness.

`GET /api/safety/events?page=1&limit=50` lists events. `POST /api/safety/hold` `{paused:boolean}` toggles server drain. `POST /api/safety/resume` `{scope,id}` uses the trip's `scope` and `subject` as strings. It does not clear unrelated holds or manual worker pauses.

## Writes

- `POST /api/libraries` `{name,path,extensions?:string[]}` → Library. Omit `extensions` for the default media allowlist; an explicit list must be nonempty, at most 64 trimmed lowercase tokens (optional leading dot stripped) matching `^[a-z0-9][a-z0-9+_-]{0,15}$`. `PUT /api/libraries/{id}` `{extensions:string[]}` replaces the allowlist and returns the updated Library; reject while scanning. Changes apply on the next scan, which captures the allowlist atomically with its start. `POST /api/libraries/{id}/scan` `{}` starts a background scan. Use `{confirmEmpty:true}` only after independently confirming that an unexpectedly empty library is genuine. `DELETE /api/libraries/{id}` removes the index only, not media or history; reject while active jobs exist.
- `POST /api/workflows` Workflow (omit ID and version for create, include both to edit) → saved Workflow. Editing creates a new version. `DELETE /api/workflows/{id}` archives a workflow without changing queued jobs.
- `POST /api/jobs` `{fileId,workflowId}` → `{id}`. `POST /api/jobs/{id}/cancel` or `/retry` `{}`. `POST /api/jobs/{id}/move` `{direction:"up"|"down"|"top"|"bottom"}` for queued jobs. Queue order is among waiting jobs only.
- `POST /api/workers/{id}/pause` `{paused:boolean}`. Pause prevents new assignments; it does not interrupt active work.
- `POST /api/workers/{id}/credential` `{action:"issue"|"rotate"|"revoke"}` → `{token}`. Issue for unassigned/revoked IDs; rotate or revoke active keys. New tokens are returned once only; revoke returns an empty string. Rotation and revocation invalidate the session, pause the worker and cancel its active job.
- `PUT /api/settings` `{scanInterval,maxAttempts}`. Deployment controls replacement independently.

## Outbound worker protocol

Registered POST routes under `/api/worker/` require `Authorization: Bearer <secret>` for the specific worker ID on every request. JSON bodies match `internal/protocol`. `register` accepts Registration and returns Session (`workerId,session`). `claim` accepts `{workerId,session,cache,incoming,mediaHealthy}` and returns Lease or 204. Claims require `conduit.safety.v1`; renders require `media.render.v3`. Leases include `cacheBudgetBytes`, `stageBudgetBytes`, `freePercent` and `cacheFloorGB`.

`heartbeat`, `complete` and `fail` accept Report and return 204 on success. Send optional `telemetry` (bounded to 512 KiB), `peakMemoryBytes` and `failureKind` only on terminal reports. Send optional `usage:{cpuPercent,memoryBytes}` only on heartbeats; CPU is finite `0–100` relative to the worker cgroup's quota and memory is positive bytes. Complete and fail rejects usage. A lease token identifies an attempt, not a job. Publish exactly the planned files into `/staging/incoming/<token>/`, then call complete while renewing the lease. A 401 is fatal for the credential; 403 means re-register; 409 means lease loss. The server derives result paths and independently validates, then commits or rejects the result. Reconnecting does not confer ownership of old leases.

Once the upload is complete, only the server may remove it, including after a lost response, cancellation or rejection. Workers clean up partial transfers and their private cache. On NFS, the old incoming path may still resolve to a result that the server has already accepted.
