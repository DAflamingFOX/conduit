# Local administration API

JSON, same-origin, base `/api`. All IDs are integers except worker IDs and step names. Time values are Unix **milliseconds**; zero means not set. Successful mutations return a JSON object (including `{}`), failures use non-2xx and `{error:string}`. SSE `GET /api/events` sends default message events for invalidations. Refresh state on connection, reconnect and notification. Clients should coalesce invalidations. Health: `GET /healthz`.

## Reads

- `GET /api/state` → `{libraries:Library[],workflows:Workflow[],workers:Worker[],jobs:Job[],recent:Job[],settings:Settings,stats:Stats}`. Jobs are active (running first, then queued in priority order); recent is the latest 8 terminal jobs. No lease secrets.
- `GET /api/files?libraryId=0&q=&page=1&limit=50` → `{items:File[],total:number}`. Zero or omitted library selects all; `q` filters path. Limit 1–200.
- `GET /api/history?q=&page=1&limit=50` → `{items:Job[],total:number}`. Searches terminal job paths; newest first. Includes attempts and artifacts.

Types below use `string` unless stated. JSON arrays are not null. Metadata and configuration are string maps.

- `Library`: `id:number,name,path` (relative, `.` means `/media`), `fileCount:number,lastScan:number,scanning:boolean,error`.
- `File`: `id:number,libraryId:number,path,size:number,modified:number,metadata`. Keys `file.ext` (lowercase with dot), `file.size` (bytes), `file.name`; video also has `media.videoCodec`, `media.width`, `media.height`, `media.duration` (seconds), `media.audioCodec`, `media.format` when available.
- `Condition`: `field,op,value`; all predicates must match. `op` is `eq`, `ne`, `contains`, `exists`, `gt` or `lt`. Missing fields do not match.
- `Workflow`: `id:number,version:number,name,libraryId:number` (0 = all), `automatic:boolean,rules:Condition[],steps:Step[]`.
- `Step`: `id,processor,input,config,when:Condition[],publish:boolean`. ID starts with a letter and contains up to 48 letters/digits/underscore/hyphen. `input` is `source` or an earlier step ID. Conditional branches whose input is skipped also skip. At least one step must publish. `file.copy`, `file.gzip`: config `{}`. `media.transcode`: `{codec:"libx264"|"libx265",crf:"23",preset:"medium",container:"mp4"|"mkv"}` (CRF 0–51; presets ultrafast, superfast, veryfast, faster, fast, medium, slow, slower, veryslow). `media.thumbnail`: `{}`. Use a `media.videoCodec exists` rule for video workflows.
- `Worker`: `id,name,capabilities:string[],hardware,lastSeen:number,online:boolean,paused:boolean`.
- `Job`: `id:number,fileId:number,path,workflowId:number,workflowName,version:number,status,progress:number` (0–1), `step,workerId,error,created:number,finished:number,attempts:Attempt[],artifacts:Artifact[]`. Status is `queued`, `running`, `succeeded`, `failed` or `cancelled`.
- `Attempt`: `id:number,workerId,status,started:number,finished:number,error`. Expired attempts have status `expired`.
- `Artifact`: `id:number,step,path,size:number,replaceable:boolean,replaced:boolean`. Path is relative to `/staging`.
- `Settings`: `scanInterval:number` (minutes 0–10080, 0 disables periodic scans), `maxAttempts:number` (1–10, cap on automatic lease recovery), `replacementEnabled:boolean` (read-only deployment flag).
- `Stats`: `files:number,bytes:number,queued:number,running:number,succeeded:number,failed:number,cancelled:number,online:number,outputBytes:number`.

### `media.render`

Use `input:"source"`. Config is a string map, including `"true"` / `"false"` flags and stringified numbers. `{}` remuxes into MKV without filtering, stereo additions or video encoding. FFprobe reports `media.audioTracks` and `media.subtitleTracks` summaries where available. Settings:

- `container`: `mkv` or `mp4`. `chapters` and `extraVideo` default true. `attachments` defaults true for MKV, must be false for MP4.
- `videoProfiles`: JSON **string** containing up to 24 ordered objects. Empty array copies. Otherwise end with exactly one `{"field":"always",...}`. Earlier rows use `field` (`width` or `height`), `op` (`eq`, `gte`, `lte`) and integer `value`. Every row has `codec` (`copy`, `libsvtav1`, `libx264`, `libx265`). For encoders include string `preset`, integer `crf`, `gop` (0 automatic) and `depth` (8 or 10). SVT also requires integer `tune`, `grain`, `lookahead` (-1 automatic) and `parallelism` (0 automatic). No free-form FFmpeg arguments.
- `skipCodecs`: comma-separated FFprobe video codec names. `hdr` and `unsafeVideo`: `copy` (default) or `reject` for encoding profiles. `smaller`: require fewer video packet bytes. `meanSSIM` and `worstSSIM`: 0 (off) to 1. `fallback`: `copy` (default) or `fail` on rejected video trials.
- `audioMode`: `all` or `languages` with `audioLanguages`. `keepNative`, `keepUnknownAudio`, `keepCommentary` default true. Optional `nativeLanguages` overrides original language detection. `stereoMix` enables extra two-channel tracks; `mixCodec` is `aac` or `libopus`, `mixBitrate` 64–512 kb/s (default 160).
- `subtitleMode`: `all`, `none` or `languages` with `subtitleLanguages`. `keepUnknownSubtitles` defaults true, `keepForced` false. Language lists are comma-separated ISO codes.

For example, a video-only policy change with all tracks retained: `{"videoProfiles":"[{\"field\":\"width\",\"op\":\"lte\",\"value\":640,\"codec\":\"copy\"},{\"field\":\"always\",\"codec\":\"libx264\",\"preset\":\"medium\",\"crf\":22,\"gop\":0,\"depth\":8}]"}`.

## Writes

- `POST /api/libraries` `{name,path}` → Library. `POST /api/libraries/{id}/scan` `{}` starts a background scan. `DELETE /api/libraries/{id}` removes the index only, not media or history; reject while active jobs exist.
- `POST /api/workflows` Workflow (omit ID and version for create, include both to edit) → saved Workflow. Editing creates a new version. `DELETE /api/workflows/{id}` archives a workflow without changing queued jobs.
- `POST /api/jobs` `{fileId,workflowId}` → `{id}`. `POST /api/jobs/{id}/cancel` or `/retry` `{}`. `POST /api/jobs/{id}/move` `{direction:"up"|"down"|"top"|"bottom"}` for queued jobs. Queue order is among waiting jobs only.
- `POST /api/workers/{id}/pause` `{paused:boolean}`. Pause prevents new assignments; it does not interrupt active work.
- `PUT /api/settings` `{scanInterval,maxAttempts}`. `POST /api/artifacts/{id}/replace` `{}` requires explicit server-side opt-in and operator confirmation in the UI. No automatic replacement.

## Outbound worker protocol

All POSTs under `/api/worker/` require `Authorization: Bearer <secret>`. JSON bodies match `internal/protocol`. `register` accepts Registration and returns Session. `claim` accepts Session and returns Lease or 204. `heartbeat`, `complete` and `fail` accept Report and return 204. A lease token identifies an attempt, not a job. Workers publish exactly the planned files into `/staging/incoming/<token>/`, then call complete while continuing to renew the lease. Conflict (409) means ownership was lost; 403 means re-register. Workers never report arbitrary result paths. The server independently validates, then commits a result or rejects it. Reconnecting does not confer ownership of old leases.

Once the upload is complete, only the server may remove it, including after a lost response, cancellation or rejection. Workers clean up partial transfers and their private cache. On NFS, the old incoming path may still resolve to a result that the server has already accepted.
