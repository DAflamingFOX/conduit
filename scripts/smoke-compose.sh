#!/usr/bin/env bash
set +x
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."

usage() {
  echo 'Usage: bash scripts/smoke-compose.sh [--prebuilt] [--interactive|--interactive-writable|--upgrade]' >&2
  exit 2
}
fail() { echo "Smoke failed: $*" >&2; exit 1; }

prebuilt=false
mode=''
for arg in "$@"; do
  case "$arg" in
    --prebuilt)
      $prebuilt && usage
      prebuilt=true ;;
    --interactive|--interactive-writable|--upgrade)
      [[ -z $mode ]] || usage
      mode=$arg ;;
    *) usage ;;
  esac
done
if [[ $mode == --upgrade ]]; then
  [[ $prebuilt == true ]] || { echo '--upgrade requires --prebuilt' >&2; usage; }
  [[ -n ${PREVIOUS_SERVER_IMAGE:-} && -n ${PREVIOUS_WORKER_IMAGE:-} && -n ${PREVIOUS_COMPOSE_FILE:-} ]] ||
    { echo '--upgrade requires PREVIOUS_SERVER_IMAGE, PREVIOUS_WORKER_IMAGE and PREVIOUS_COMPOSE_FILE' >&2; usage; }
  [[ -f $PREVIOUS_COMPOSE_FILE ]] || { echo "PREVIOUS_COMPOSE_FILE not found: $PREVIOUS_COMPOSE_FILE" >&2; usage; }
fi
if $prebuilt; then
  if [[ -n $mode ]]; then
    [[ -n ${SERVER_IMAGE:-} && -n ${WORKER_IMAGE:-} ]] ||
      { echo '--prebuilt with an interactive or upgrade mode requires SERVER_IMAGE and WORKER_IMAGE' >&2; usage; }
    export SERVER_IMAGE WORKER_IMAGE
  else
    export SERVER_IMAGE=${SERVER_IMAGE:-${DOCKERHUB_NAMESPACE:-daflamingfox}/conduit-server:${CONDUIT_TAG:-local}}
    export WORKER_IMAGE=${WORKER_IMAGE:-${DOCKERHUB_NAMESPACE:-daflamingfox}/conduit-worker:${CONDUIT_TAG:-local}}
  fi
else
  export CONDUIT_TAG=local SERVER_IMAGE=conduit-server:local WORKER_IMAGE=conduit-worker:local
fi
if [[ $mode == --upgrade ]]; then
  [[ $SERVER_IMAGE != "$PREVIOUS_SERVER_IMAGE" && $WORKER_IMAGE != "$PREVIOUS_WORKER_IMAGE" ]] ||
    { echo 'candidate and previous image references must be distinct' >&2; usage; }
  candidate_server_image=$SERVER_IMAGE
  candidate_worker_image=$WORKER_IMAGE
  previous_server_image=$PREVIOUS_SERVER_IMAGE
  previous_worker_image=$PREVIOUS_WORKER_IMAGE
  previous_compose=(docker compose --env-file /dev/null -f "$PREVIOUS_COMPOSE_FILE")
  candidate_compose=(docker compose --env-file /dev/null -f compose.yaml)
fi
audio_codec=${SMOKE_AUDIO_CODEC:-ac3}
case "$audio_codec" in
  ac3|eac3|alac) ;;
  *) echo 'SMOKE_AUDIO_CODEC must be ac3, eac3 or alac' >&2; exit 2 ;;
esac
unset COMPOSE_ENV_FILES COMPOSE_FILE COMPOSE_PROFILES
export COMPOSE_DISABLE_ENV_FILE=1
export BIND_ADDRESS=127.0.0.1 PORT=18649 ADMIN_USERS=pilot WORKER_ID=worker-1 WORKER_NAME=Smoke
export SERVER_MEDIA_MODE=ro ENABLE_REPLACEMENT=false
export MEDIA_CHECK_PATH='' MEDIA_CHECK_SHA256='' STAGING_CHECK_SHA256=''
export CONDUIT_USER="$(id -u):$(id -g)"
if [[ $(docker info --format '{{json .SecurityOptions}}') == *rootless* ]]; then
  export CONDUIT_USER=0:0
fi

if (exec 3<>/dev/tcp/127.0.0.1/18649) 2>/dev/null; then fail 'backend port occupied'; fi
root=$(mktemp -d)
if [[ $mode == --upgrade ]]; then state=$root/state; else state=$root; fi
export COMPOSE_PROJECT_NAME="conduit-smoke-$(openssl rand -hex 8)"
export MEDIA_PATH=$state/media STAGING_PATH=$state/staging CONFIG_PATH=$state/config AUTH_PATH=$state/auth
export ADMIN_PROXY_TOKEN_PATH=$state/proxy-token
curl_conf=$state/curl.conf
compose=(docker compose --env-file /dev/null -f compose.yaml)
started=false
keep_fixture=false
if [[ $mode == --upgrade ]]; then keep_fixture=true; fi
cleanup() {
  local status=$?
  set +e
  for pid in ${proxy_pid:-} ${events_pid:-}; do
    kill "$pid" 2>/dev/null
    wait "$pid" 2>/dev/null
  done
  if $started && ! "${compose[@]}" down --volumes; then
    echo "Teardown failed for $COMPOSE_PROJECT_NAME; retained $root" >&2
    exit 1
  fi
  if [[ $keep_fixture == true && $status -ne 0 ]]; then
    echo "Retained private smoke fixture: $root" >&2
  else
    rm -rf -- "$root" || exit 1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
trap 'echo "Smoke command failed at line $LINENO" >&2' ERR
mkdir -p "$MEDIA_PATH" "$STAGING_PATH/incoming" "$CONFIG_PATH" "$AUTH_PATH"
openssl rand -hex 32 > "$ADMIN_PROXY_TOKEN_PATH"
printf 'header = "X-Conduit-Proxy-Token: %s"\nheader = "X-Conduit-User: pilot"\n' "$(<"$ADMIN_PROXY_TOKEN_PATH")" > "$curl_conf"
sha() { sha256sum "$1" | cut -d' ' -f1; }
video_offset() {
  local file=$1 first start
  first=$(ffprobe -v error -select_streams V:0 -show_entries frame=pts_time -of default=nw=1:nk=1 "$file" | sed -n '1p')
  start=$(ffprobe -v error -show_entries format=start_time -of default=nw=1:nk=1 "$file" | sed -n '1p')
  awk -v a="$first" -v b="$start" 'BEGIN { d = a - b; if (d < 0) d = 0; printf "%.6f", d }'
}
if [[ $mode == --interactive-writable ]]; then
  export SERVER_MEDIA_MODE=rw ENABLE_REPLACEMENT=true
fi
if [[ $mode == --interactive-writable || $mode == --upgrade ]]; then
  export MEDIA_CHECK_PATH=.conduit-volume
  openssl rand -hex 32 > "$MEDIA_PATH/$MEDIA_CHECK_PATH"
  openssl rand -hex 32 > "$STAGING_PATH/incoming/.conduit-volume"
  MEDIA_CHECK_SHA256=$(sha "$MEDIA_PATH/$MEDIA_CHECK_PATH")
  STAGING_CHECK_SHA256=$(sha "$STAGING_PATH/incoming/.conduit-volume")
  [[ $MEDIA_CHECK_SHA256 != "$STAGING_CHECK_SHA256" ]] || fail 'markers must be independently generated'
  export MEDIA_CHECK_SHA256 STAGING_CHECK_SHA256
fi
input=$MEDIA_PATH/test.mkv
generate=(ffmpeg -nostdin -v error -f lavfi -i testsrc2=size=320x180:rate=24:duration=4 -f lavfi -i sine=duration=4
  -c:v libx264 -preset ultrafast -c:a pcm_s16le -ac 6 -metadata:s:a:0 language=eng)
if [[ $mode != --interactive-writable ]]; then
  "${generate[@]}" "$input"
fi
if ! $prebuilt; then
  "${compose[@]}" -f compose.override.yaml build
fi

base=http://127.0.0.1:18649
public=(curl -q -sS --noproxy '*' --max-time 10)
worker='any(.workers[]; .id == "worker-1" and .online and (.capabilities | contains(["conduit.safety.v1","media.render.v3"])))'
api() {
  local route=$1
  shift
  "${public[@]}" --fail-with-body --config "$curl_conf" -H 'Content-Type: application/json' "$base/api/$route" "$@"
}
post() { api "$1" --data "$2"; }
api_code() {
  local method=$1 route=$2 body=${3-}
  if [[ -n $body ]]; then
    "${public[@]}" --config "$curl_conf" -o /dev/null -w '%{http_code}' -X "$method" -H 'Content-Type: application/json' --data "$body" "$base/api/$route"
  else
    "${public[@]}" --config "$curl_conf" -o /dev/null -w '%{http_code}' -X "$method" "$base/api/$route"
  fi
}
url_code() {
  local method=$1 url=$2
  shift 2
  "${public[@]}" --config "$curl_conf" -o /dev/null -w '%{http_code}' -X "$method" "$@" "$url"
}
anon_code() {
  local method=$1 url=$2
  "${public[@]}" -o /dev/null -w '%{http_code}' -X "$method" "$url"
}
await_json() {
  local route=$1 expr=$2 timeout=${3:-60}
  local until=$((SECONDS + timeout)) payload
  while (( SECONDS < until )); do
    payload=$(api "$route")
    if jq -e "$expr" >/dev/null <<<"$payload"; then return; fi
    sleep 0.5
  done
  fail "timed out awaiting $route: $expr"
}
header_value() {
  local file=$1 want=${2,,} line key value
  while IFS= read -r line; do
    line=${line%$'\r'}
    key=${line%%:*}
    [[ $key == "$line" ]] && continue
    if [[ ${key,,} == "$want" ]]; then
      value=${line#*:}
      printf '%s' "${value# }"
      return 0
    fi
  done < "$file"
  return 1
}
expect_header() {
  local file=$1 name=$2 want=$3 got
  got=$(header_value "$file" "$name") || fail "missing $name header"
  [[ $got == "$want" ]] || fail "$name header '$got' expected '$want'"
}
check_media_side() {
  local id=$1 handle=$2 side=$3 local_file=$4
  local url="$base/api/replacements/$id/$handle/$side" code size digest got
  size=$(stat -c %s "$local_file")
  digest=$(sha "$local_file")
  code=$("${public[@]}" --config "$curl_conf" --head -D "$root/head-$side.headers" -o /dev/null -w '%{http_code}' "$url")
  [[ $code == 200 ]] || fail "$side HEAD returned $code"
  expect_header "$root/head-$side.headers" content-length "$size"
  expect_header "$root/head-$side.headers" cache-control no-store
  expect_header "$root/head-$side.headers" x-content-type-options nosniff
  code=$("${public[@]}" --config "$curl_conf" --max-time 60 -D "$root/dl-$side.headers" -o "$root/dl-$side.bin" -w '%{http_code}' "$url?download=1")
  [[ $code == 200 ]] || fail "$side download returned $code"
  [[ $(sha "$root/dl-$side.bin") == "$digest" ]] || fail "$side download hash mismatch"
  got=$(header_value "$root/dl-$side.headers" content-disposition) || fail "$side download missing attachment header"
  [[ $got == attachment\;* ]] || fail "$side download is not an attachment"
  expect_header "$root/dl-$side.headers" cache-control no-store
  expect_header "$root/dl-$side.headers" x-content-type-options nosniff
  code=$("${public[@]}" --config "$curl_conf" -H 'Range: bytes=11-47' -D "$root/range-$side.headers" -o "$root/range-$side.bin" -w '%{http_code}' "$url")
  [[ $code == 206 ]] || fail "$side range returned $code"
  dd if="$local_file" bs=1 skip=11 count=37 status=none | cmp - "$root/range-$side.bin" || fail "$side exact range body mismatch"
  expect_header "$root/range-$side.headers" content-range "bytes 11-47/$size"
  expect_header "$root/range-$side.headers" cache-control no-store
  expect_header "$root/range-$side.headers" x-content-type-options nosniff
  code=$("${public[@]}" --config "$curl_conf" -H 'Range: bytes=-5' -D "$root/suffix-$side.headers" -o "$root/suffix-$side.bin" -w '%{http_code}' "$url")
  [[ $code == 206 ]] || fail "$side suffix range returned $code"
  tail -c 5 "$local_file" | cmp - "$root/suffix-$side.bin" || fail "$side suffix range body mismatch"
  expect_header "$root/suffix-$side.headers" content-range "bytes $((size - 5))-$((size - 1))/$size"
  expect_header "$root/suffix-$side.headers" cache-control no-store
  expect_header "$root/suffix-$side.headers" x-content-type-options nosniff
  code=$("${public[@]}" --config "$curl_conf" -H "Range: bytes=$size-" -D "$root/unsat-$side.headers" -o /dev/null -w '%{http_code}' "$url")
  [[ $code == 416 ]] || fail "$side unsatisfiable range returned $code"
  expect_header "$root/unsat-$side.headers" cache-control no-store
  expect_header "$root/unsat-$side.headers" x-content-type-options nosniff
}
wait_job_report() {
  local id=$1 out=$2 timeout=${3:-120}
  local until=$((SECONDS + timeout)) status
  while (( SECONDS < until )); do
    api "jobs/$id/report" > "$out"
    status=$(jq -r '.status' "$out")
    case "$status" in
      succeeded) return 0 ;;
      failed|cancelled) fail "job $id $status" ;;
    esac
    sleep 0.5
  done
  fail "timed out awaiting job $id"
}
wait_history_path() {
  local name=$1 timeout=${2:-120}
  local until=$((SECONDS + timeout)) payload status
  while (( SECONDS < until )); do
    payload=$(api "history?q=$name&limit=50")
    status=$(jq -r --arg name "$name" '[.items[] | select(.path == $name and (.status == "failed" or .status == "cancelled")) | .status] | first // empty' <<<"$payload")
    [[ -z $status ]] || fail "job for $name $status"
    if jq -e --arg name "$name" '[.items[] | select(.path == $name and .status == "succeeded" and (.artifacts | length) == 1)] | length > 0' >/dev/null <<<"$payload"; then
      found_job_id=$(jq -er --arg name "$name" '[.items[] | select(.path == $name and .status == "succeeded" and (.artifacts | length) == 1)] | first | .id' <<<"$payload")
      found_artifact_id=$(jq -er --arg name "$name" --argjson job "$found_job_id" '.items[] | select(.id == $job) | .artifacts[0].id' <<<"$payload")
      found_artifact_path=$(jq -er --argjson job "$found_job_id" '.items[] | select(.id == $job) | .artifacts[0].path' <<<"$payload")
      return 0
    fi
    sleep 0.5
  done
  fail "timed out awaiting job for $name"
}
run_media() {
  if [[ $mode == --interactive-writable ]]; then
    "${compose[@]}" exec -T server "$@"
  else
    "$@"
  fi
}
automatic_workflow() {
  local name=$1 file=$2 step=$3 config=$4 graph
  graph=$(jq -nc --argjson library "$library" --arg name "$name" --arg file "$file" --arg step "$step" --argjson config "$config" \
    '{name:$name,libraryId:$library,automatic:true,rules:[{field:"file.name",op:"eq",value:$file}],steps:[{id:$step,processor:"media.render",input:"source",config:$config,publish:true}]}')
  post workflows "$graph" | jq -e --arg name "$name" --arg file "$file" --arg step "$step" '
    .name == $name and .automatic == true and (.rules | length) == 1 and
    .rules[0].field == "file.name" and .rules[0].op == "eq" and .rules[0].value == $file and
    (.steps | length) == 1 and .steps[0].id == $step and .steps[0].processor == "media.render" and
    .steps[0].input == "source" and .steps[0].publish == true
  ' >/dev/null
}
check_schema() {
  local db=$1 want=$2 version integrity fk
  [[ -f $db ]] || fail "missing database: $db"
  version=$(sqlite3 -readonly "$db" 'PRAGMA user_version;')
  [[ $version == "$want" ]] || fail "schema version $version, expected $want"
  integrity=$(sqlite3 -readonly "$db" 'PRAGMA integrity_check;')
  [[ $integrity == ok ]] || fail "integrity_check failed: $integrity"
  fk=$(sqlite3 -readonly "$db" 'PRAGMA foreign_key_check;')
  [[ -z $fk ]] || fail 'foreign_key_check returned rows'
}
db_snapshot() {
  local db=$1 out=$2 id=$3
  mkdir -p "$out"
  sqlite3 -readonly "$db" "SELECT report_json FROM artifact_checks WHERE artifact_id=$id;" > "$out/report-raw.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT j.id,j.file_id,j.workflow_id,j.version,t.id,t.worker_id,a.id,a.path FROM jobs j JOIN attempts t ON t.job_id=j.id JOIN artifacts a ON a.job_id=j.id WHERE a.id=$id ORDER BY t.id;" > "$out/ids.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,file_id,workflow_id,version,status,error FROM jobs ORDER BY id;" > "$out/jobs.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,job_id,worker_id,status,error FROM attempts ORDER BY id;" > "$out/attempts.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,job_id,step,path,size,replaceable,replaced,retired FROM artifacts ORDER BY id;" > "$out/artifacts.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT artifact_id,source_sha256,output_sha256,decision FROM artifact_checks ORDER BY artifact_id;" > "$out/checks.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT worker_id,hex(digest),generation,created,coalesce(revoked,'') FROM worker_credentials ORDER BY worker_id;" > "$out/worker-credentials.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,name FROM workers ORDER BY id;" > "$out/workers.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,actor,action,state,created FROM change_batches ORDER BY id;" > "$out/change-batches.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,batch_id,artifact_id,file_id,action,phase,old_hash,new_hash,backup_state,error FROM file_changes ORDER BY id;" > "$out/file-changes.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,actor,expires,used FROM reviews ORDER BY id;" > "$out/reviews.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT id,created,scope,subject,kind,reason,cleared FROM safety_events ORDER BY id;" > "$out/safety-events.txt"
  sqlite3 -readonly -noheader -separator '|' "$db" "SELECT scope,subject,event_id FROM safety_holds ORDER BY scope,subject;" > "$out/safety-holds.txt"
}
tree_manifest() {
  local dir=$1 out=$2
  (
    cd "$dir"
    echo '--tree--'
    find . -printf '%P\t%y\t%m\t%U\t%G\t%s\t%T@\t%l\n' | LC_ALL=C sort
    echo '--xattrs--'
    getfattr -d -m - -R . 2>/dev/null | awk '!/^security\.selinux=/' | LC_ALL=C sort
    echo '--acls--'
    getfacl -p -R . 2>/dev/null | LC_ALL=C sort
    echo '--hashes--'
    find . -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum
  ) > "$out"
}
volume_manifest() {
  local out=$1
  tree_manifest "$MEDIA_PATH" "$root/.manifest-media"
  tree_manifest "$STAGING_PATH" "$root/.manifest-staging"
  {
    echo '--media--'
    cat "$root/.manifest-media"
    echo '--staging--'
    cat "$root/.manifest-staging"
  } > "$out"
  rm -f "$root/.manifest-media" "$root/.manifest-staging"
}
make_copy() {
  local src=$1 dest=$2 label=$3
  [[ -d $src ]] || fail "$label source missing"
  [[ ! -e $dest ]] || fail "$label destination must be fresh"
  mkdir "$dest"
  if ! tar --xattrs --acls --numeric-owner -C "$src" -cpf - . | tar --xattrs --acls --numeric-owner --same-owner -C "$dest" -xpf -; then
    fail "$label offline copy failed"
  fi
  tree_manifest "$src" "$root/verify-$label-src.txt"
  tree_manifest "$dest" "$root/verify-$label-dst.txt"
  if ! cmp -s "$root/verify-$label-src.txt" "$root/verify-$label-dst.txt"; then
    diff -u "$root/verify-$label-src.txt" "$root/verify-$label-dst.txt" > "$root/upgrade/diff-$label-copy.txt" 2>&1 || true
    fail "$label offline copy verification failed"
  fi
}
assert_same() {
  local label=$1 want=$2 got=$3
  if [[ ! -f $want || ! -f $got ]]; then
    mkdir -p "$root/upgrade"
    echo "missing $want or $got" > "$root/upgrade/diff-$label.txt"
    fail "upgrade discrepancy: $label"
  fi
  if ! cmp -s "$want" "$got"; then
    mkdir -p "$root/upgrade"
    diff -u "$want" "$got" > "$root/upgrade/diff-$label.txt" 2>&1 || true
    fail "upgrade discrepancy: $label (private diff retained)"
  fi
}
compare_snapshots() {
  local label=$1 want=$2 got=$3 name
  shift 3
  for name in "$@"; do
    assert_same "$label-$name" "$want/$name.txt" "$got/$name.txt"
  done
}
use_previous() {
  export SERVER_IMAGE="$previous_server_image" WORKER_IMAGE="$previous_worker_image"
  compose=("${previous_compose[@]}")
}
use_candidate() {
  export SERVER_IMAGE="$candidate_server_image" WORKER_IMAGE="$candidate_worker_image"
  compose=("${candidate_compose[@]}")
}
switch_state() {
  state=$1
  export MEDIA_PATH=$state/media STAGING_PATH=$state/staging CONFIG_PATH=$state/config AUTH_PATH=$state/auth
  export ADMIN_PROXY_TOKEN_PATH=$state/proxy-token
  curl_conf=$state/curl.conf
  db=$CONFIG_PATH/conduit.db
}
check_backup() {
  local expected=$1 n
  local -a entries=()
  backup_dir=$CONFIG_PATH/backups
  [[ -d $backup_dir ]] || fail 'missing automatic backup directory'
  [[ $(stat -c %a "$backup_dir") == 700 ]] || fail 'backup directory is not private (0700)'
  mapfile -d '' -t entries < <(find "$backup_dir" -mindepth 1 -maxdepth 1 -printf '%p\0')
  (( ${#entries[@]} == 1 )) || fail 'expected exactly one automatic backup'
  backup_file=${entries[0]}
  [[ -f $backup_file && ! -L $backup_file ]] || fail 'backup entry is not a regular file'
  [[ ${backup_file##*/} == conduit.db-v6-*.db ]] || fail 'backup is not the schema-6 pre-migration copy'
  [[ $(stat -c %a "$backup_file") == 600 ]] || fail 'backup file is not mode 0600'
  check_schema "$backup_file" 6
  db_snapshot "$backup_file" "$root/upgrade/backup" "$artifact"
  for n in report-raw ids jobs attempts artifacts checks worker-credentials workers change-batches file-changes safety-events safety-holds; do
    assert_same "backup-$n" "$expected/$n.txt" "$root/upgrade/backup/$n.txt"
  done
  backup_listing=$(find "$backup_dir" -mindepth 1 -maxdepth 1 -printf '%f|%s|%m|%T@\n' | LC_ALL=C sort)
  backup_sha=$(sha "$backup_file")
}
check_backup_unchanged() {
  local listing
  listing=$(find "$backup_dir" -mindepth 1 -maxdepth 1 -printf '%f|%s|%m|%T@\n' | LC_ALL=C sort)
  [[ -f $backup_file && $listing == "$backup_listing" && $(sha "$backup_file") == "$backup_sha" ]] ||
    fail 'automatic backup changed or a second backup was created'
}
upgrade_old_stack() {
  use_previous
  started=true
  "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60
  "${public[@]}" -f "$base/healthz" | jq -e '.status == "ok"' >/dev/null
  await_json state "$worker and .settings.replacementEnabled == false" 120
  api safety | jq -e '.markers == true and .media.healthy and .stage.healthy' >/dev/null
  settings=$(api state | jq -ec '.safety | .cacheFloorGB = 0')
  api safety -X PUT --data "$settings" >/dev/null
  library=$(post libraries '{"name":"Smoke","path":"."}' | jq -er '.id')
  graph=$(jq -nc --argjson library "$library" '{name:"Smoke surround",libraryId:$library,automatic:false,steps:[
    {id:"width",processor:"flow.branch",when:[{field:"media.width",op:"gte",value:"320"}],
     then:[{id:"mix",processor:"media.stereo",config:{stereoMix:"true"}}]},
    {id:"publish",processor:"media.render",input:"source",config:{container:"mkv"},publish:true}
  ]}')
  workflow=$(post workflows "$graph" | jq -er '.id')
  post "libraries/$library/scan" '{}' >/dev/null
  await_json state '.libraries[0] | .fileCount == 1 and .lastScan > 0 and (.scanning | not) and .error == ""' 120
  file=$(api "files?libraryId=$library&q=test.mkv&limit=50" | jq -er '.items[] | select(.path == "test.mkv") | .id')
  job=$(post jobs "{\"fileId\":$file,\"workflowId\":$workflow}" | jq -er '.id')
  wait_job_report "$job" "$root/upgrade/report-baseline.json" 120
  jq -e --arg source "$original" '
    .status == "succeeded" and (.attempts | length) == 1 and .attempts[0].available and
    (.artifacts | length) == 1 and
    (.artifacts[0] | .decision == "verified" and .sourceSHA256 == $source)' "$root/upgrade/report-baseline.json" >/dev/null
  artifact=$(jq -er '.artifacts[0].id' "$root/upgrade/report-baseline.json")
  output_sha=$(jq -er '.artifacts[0].outputSHA256' "$root/upgrade/report-baseline.json")
  output=$(find "$STAGING_PATH/results" -type f -print -quit)
  [[ -n $output ]] || fail 'missing baseline staged output'
  [[ $(sha "$output") == "$output_sha" ]] || fail 'baseline staged output hash mismatch'
  post changes/preview "{\"action\":\"install\",\"artifactIds\":[$artifact]}" > "$root/upgrade/preview-baseline.json"
  old_review=$(jq -er '.reviewId' "$root/upgrade/preview-baseline.json")
  old_review_expires=$(jq -er '.expires' "$root/upgrade/preview-baseline.json")
  jq -e --argjson id "$artifact" '(.items | length) == 1 and .items[0].artifactId == $id and .items[0].action == "install"' "$root/upgrade/preview-baseline.json" >/dev/null
  post safety/hold '{"paused":true}' >/dev/null
  await_json state '(.jobs | length) == 0 and (.stats.running == 0) and (.libraries[0].scanning | not)' 120
  api analyses | jq -e '[.items[] | select(.status == "running")] | length == 0' >/dev/null
  api changes | jq -e '.total == 0' >/dev/null
  api state | jq -e '[.holds[] | select(.scope == "server" and .subject == "drain" and .cleared == 0)] | length == 1' >/dev/null
  api safety | jq -Sc '{settings:{freePercent, cacheFloorGB, failureLimit, rejectionPercent, failedRetentionDays, dailyReplacements, backupDays, autoPurgeBackups}, markers, holds}' > "$root/upgrade/safety-baseline.json"
  api state | jq -Sc '[.workers[] | {id,name,credential}]' > "$root/upgrade/workers-baseline.json"
  old_worker_seen=$(api state | jq -er '.workers[] | select(.id == "worker-1") | .lastSeen')
  "${compose[@]}" stop worker
  "${compose[@]}" stop server
}
run_upgrade() {
  local db now_ms code handle body pass cmp_json qcount name n evcount regen
  command -v sqlite3 >/dev/null || fail 'sqlite3 is required for --upgrade'
  command -v getfattr >/dev/null || fail 'getfattr is required for --upgrade'
  command -v getfacl >/dev/null || fail 'getfacl is required for --upgrade'
  mkdir -p "$root/upgrade"
  upgrade_old_stack
  db=$CONFIG_PATH/conduit.db
  check_schema "$db" 6
  db_snapshot "$db" "$root/upgrade/baseline" "$artifact"
  [[ -s $root/upgrade/baseline/report-raw.txt ]] || fail 'missing original raw report'
  [[ $(wc -l < "$root/upgrade/baseline/ids.txt") == 1 ]] || fail 'unexpected baseline attempt rows'
  volume_manifest "$root/upgrade/volumes-baseline.txt"
  make_copy "$root/state" "$root/rollback" rollback
  make_copy "$root/state" "$root/migration" migration
  "${compose[@]}" down --volumes
  started=false
  switch_state "$root/migration"
  use_candidate
  refreshed=false
  while :; do
    started=true
    "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60 server
    "${public[@]}" -f "$base/healthz" | jq -e '.status == "ok"' >/dev/null
    now_ms=$(( $(date +%s%N) / 1000000 ))
    if (( now_ms + 1000 < old_review_expires )); then break; fi
    if $refreshed; then fail 'old schema-6 preview expired during upgrade startup'; fi
    refreshed=true
    "${compose[@]}" down --volumes
    started=false
    rm -rf -- "$root/migration"
    make_copy "$root/state" "$root/migration" migration-refresh
    switch_state "$root/migration"
    use_previous
    started=true
    "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60 server
    "${public[@]}" -f "$base/healthz" | jq -e '.status == "ok"' >/dev/null
    body=$(jq -nc --argjson id "$artifact" '{action:"install",artifactIds:[$id]}')
    post changes/preview "$body" > "$root/upgrade/preview-refreshed.json"
    old_review=$(jq -er '.reviewId' "$root/upgrade/preview-refreshed.json")
    old_review_expires=$(jq -er '.expires' "$root/upgrade/preview-refreshed.json")
    jq -e --argjson id "$artifact" '(.items | length) == 1 and .items[0].artifactId == $id and .items[0].action == "install"' "$root/upgrade/preview-refreshed.json" >/dev/null
    "${compose[@]}" stop server
    "${compose[@]}" down --volumes
    started=false
    check_schema "$CONFIG_PATH/conduit.db" 6
    use_candidate
    switch_state "$root/migration"
  done
  now_ms=$(( $(date +%s%N) / 1000000 ))
  (( now_ms + 1000 < old_review_expires )) || fail 'old preview expired before legacy review rejection'
  body=$(jq -nc --arg rid "$old_review" '{reviewId:$rid,acknowledgedArtifactIds:[]}')
  code=$(api_code POST changes "$body")
  [[ $code == 409 ]] || fail "legacy install review returned $code, expected 409"
  api changes | jq -e '.total == 0' >/dev/null
  api "changes?state=reserved" | jq -e '.total == 0' >/dev/null
  volume_manifest "$root/upgrade/volumes-legacy-review.txt"
  assert_same 'files-after-legacy-review' "$root/upgrade/volumes-baseline.txt" "$root/upgrade/volumes-legacy-review.txt"
  api "history?q=test.mkv&limit=10" | jq -e --argjson job "$job" '.total >= 1 and any(.items[]; .id == $job and .status == "succeeded")' >/dev/null
  api "jobs/$job/report" > "$root/upgrade/report-candidate.json"
  assert_same 'history-report-candidate' "$root/upgrade/report-baseline.json" "$root/upgrade/report-candidate.json"
  api state | jq -e '[.holds[] | select(.scope == "server" and .subject == "drain" and .cleared == 0)] | length == 1' >/dev/null
  "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60 worker
  await_json state 'any(.workers[]; .id == "worker-1" and .online and .credential == "active" and .lastSeen > '"$old_worker_seen"' and (.capabilities | contains(["conduit.safety.v1","media.render.v3"])))' 120
  api state | jq -e '[.workers[].id] == ["worker-1"]' >/dev/null
  post safety/hold '{"paused":false}' >/dev/null
  api state | jq -e '[.holds[] | select(.scope == "server" and .subject == "drain")] | length == 0' >/dev/null
  "${compose[@]}" stop worker
  "${compose[@]}" stop server
  check_schema "$db" 7
  db_snapshot "$db" "$root/upgrade/migrated" "$artifact"
  compare_snapshots migrated "$root/upgrade/baseline" "$root/upgrade/migrated" report-raw ids jobs attempts artifacts checks worker-credentials workers change-batches file-changes
  check_backup "$root/upgrade/baseline"
  started=true
  "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60
  "${public[@]}" -f "$base/healthz" | jq -e '.status == "ok"' >/dev/null
  await_json state "$worker" 120
  check_backup_unchanged
  for pass in 1 2; do
    cmp_json=$(post "replacements/$artifact/compare" '{}')
    handle=$(jq -er '.handle' <<<"$cmp_json")
    jq -e '.quality.copied == true and .quality.count == 0 and .blocked != "" and (.findings | length) > 0' <<<"$cmp_json" >/dev/null
    api "replacements/$artifact/$handle/frames?page=1&limit=50" | jq -e '.total == 0 and .items == []' >/dev/null
  done
  api changes | jq -e '.total == 0' >/dev/null
  api state | jq -e '.pendingReplacements == 1 and (.holds | length) == 0' >/dev/null
  volume_manifest "$root/upgrade/volumes-after-compare.txt"
  assert_same 'volumes-after-compare' "$root/upgrade/volumes-baseline.txt" "$root/upgrade/volumes-after-compare.txt"
  "${compose[@]}" stop worker
  "${compose[@]}" stop server
  check_schema "$db" 7
  db_snapshot "$db" "$root/upgrade/migrated-after" "$artifact"
  compare_snapshots migrated-after "$root/upgrade/baseline" "$root/upgrade/migrated-after" report-raw ids jobs attempts artifacts checks worker-credentials workers change-batches file-changes
  evcount=$(sqlite3 -readonly "$db" "SELECT count(*) FROM review_evidence WHERE artifact_id=$artifact;")
  [[ $evcount == 1 ]] || fail 'expected one review_evidence row'
  regen=$(sqlite3 -readonly "$db" "SELECT count(*) FROM review_evidence WHERE artifact_id=$artifact AND regenerated IS NOT NULL;")
  [[ $regen == 1 ]] || fail 'expected one supplemental evidence row'
  [[ $(sqlite3 -readonly "$db" "SELECT count(*) FROM review_pages WHERE artifact_id=$artifact;") == 0 ]] || fail 'copied video should have no dip pages'
  [[ $(sqlite3 -readonly "$db" "SELECT count(*) FROM change_batches;") == 0 ]] || fail 'reservation batch created'
  [[ $(sqlite3 -readonly "$db" "SELECT count(*) FROM file_changes;") == 0 ]] || fail 'reservation created'
  [[ $(sqlite3 -readonly "$db" "SELECT count(*) FROM pending_changes;") == 0 ]] || fail 'pending reservation created'
  check_backup_unchanged
  volume_manifest "$root/upgrade/volumes-before-rollback.txt"
  assert_same 'volumes-before-rollback' "$root/upgrade/volumes-baseline.txt" "$root/upgrade/volumes-before-rollback.txt"
  "${compose[@]}" down --volumes
  started=false
  use_previous
  switch_state "$root/rollback"
  tree_manifest "$root/state" "$root/verify-state-before-rollback.txt"
  tree_manifest "$root/rollback" "$root/verify-rollback-before-launch.txt"
  assert_same 'rollback-copy-before-launch' "$root/verify-state-before-rollback.txt" "$root/verify-rollback-before-launch.txt"
  db=$CONFIG_PATH/conduit.db
  check_schema "$db" 6
  started=true
  "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60 server
  "${public[@]}" -f "$base/healthz" | jq -e '.status == "ok"' >/dev/null
  api state >/dev/null
  "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60 worker
  await_json state 'any(.workers[]; .id == "worker-1" and .online and .credential == "active")' 120
  api "jobs/$job/report" > "$root/upgrade/report-rollback.json"
  assert_same 'rollback-report' "$root/upgrade/report-baseline.json" "$root/upgrade/report-rollback.json"
  api safety | jq -Sc '{settings:{freePercent, cacheFloorGB, failureLimit, rejectionPercent, failedRetentionDays, dailyReplacements, backupDays, autoPurgeBackups}, markers, holds}' > "$root/upgrade/safety-rollback.json"
  assert_same 'rollback-safety' "$root/upgrade/safety-baseline.json" "$root/upgrade/safety-rollback.json"
  api state | jq -Sc '[.workers[] | {id,name,credential}]' > "$root/upgrade/workers-rollback.json"
  assert_same 'rollback-workers' "$root/upgrade/workers-baseline.json" "$root/upgrade/workers-rollback.json"
  volume_manifest "$root/upgrade/volumes-rollback.txt"
  assert_same 'rollback-volumes' "$root/upgrade/volumes-baseline.txt" "$root/upgrade/volumes-rollback.txt"
  "${compose[@]}" stop worker
  "${compose[@]}" stop server
  check_schema "$db" 6
  db_snapshot "$db" "$root/upgrade/rollback" "$artifact"
  compare_snapshots rollback "$root/upgrade/baseline" "$root/upgrade/rollback" report-raw ids jobs attempts artifacts checks worker-credentials workers change-batches file-changes reviews safety-events safety-holds
  volume_manifest "$root/upgrade/volumes-rollback-stopped.txt"
  assert_same 'rollback-volumes-stopped' "$root/upgrade/volumes-baseline.txt" "$root/upgrade/volumes-rollback-stopped.txt"
}

if [[ $mode == --upgrade ]]; then
  original=$(sha "$input")
  run_upgrade
  echo 'Smoke passed: verified schema 6 to 7 upgrade, legacy review rejection, backup, comparisons and rollback.'
  exit 0
fi

up() { "${compose[@]}" up --no-build --pull never -d --wait --wait-timeout 60; }
started=true
up
if [[ $mode == --interactive-writable ]]; then
  # Match the creator's security context to the one used for the swap file.
  # Never relabel a mount or relax the installer's metadata checks.
  "${compose[@]}" exec -T server "${generate[@]}" /media/test.mkv
fi
original=$(sha "$input")

"${public[@]}" -f "$base/healthz" | jq -e '.status == "ok"' >/dev/null
for path in / /api/state /api/events; do
  [[ $("${public[@]}" -o /dev/null -w '%{http_code}' "$base$path") == 401 ]] || fail "anonymous $path not denied"
done
await_json state "$worker"
api state | jq -e --argjson enabled "$ENABLE_REPLACEMENT" '.settings.replacementEnabled == $enabled' >/dev/null
settings=$(api state | jq -ec '.safety | .cacheFloorGB = 0')
api safety -X PUT --data "$settings" >/dev/null
post workers/worker-1/pause '{"paused":true}' >/dev/null
library=$(post libraries '{"name":"Smoke","path":"."}' | jq -er '.id')
post "libraries/$library/scan" '{}' >/dev/null
await_json state '.libraries[0] | .fileCount == 1 and .lastScan > 0 and (.scanning | not) and .error == ""'
graph=$(jq -nc --argjson library "$library" '{name:"Smoke surround",libraryId:$library,automatic:false,steps:[
  {id:"width",processor:"flow.branch",when:[{field:"media.width",op:"gte",value:"320"}],
   then:[{id:"mix",processor:"media.stereo",config:{stereoMix:"true"}}]},
  {id:"publish",processor:"media.render",input:"source",config:{container:"mkv"},publish:true}
]}')
selection=$(post workflows "$graph" | jq -ec '{libraryId,workflowId:.id,version}')
analysis=$(post analyses "$selection" | jq -er '.id')
await_json "analyses/$analysis" '.status == "completed" and .processed == 1 and .total == 1'
file=$(api "analyses/$analysis/items" | jq -er 'select(.total == 1) | .items[0] | select(.category == "tracks" and .path == "test.mkv") | .fileId')
item=analyses/$analysis/items/$file
api "$item" | jq -e '.details.operations[0].preview.details | .videoAction == "copy" and [.streams[].action] == ["copy","copy","mix"]' >/dev/null
api state | jq -e '(.jobs | length) == 0 and (.recent | length) == 0 and .workers[0].paused' >/dev/null
api history | jq -e '.total == 0' >/dev/null
[[ -z $(find "$STAGING_PATH" -type f ! -name .conduit-volume -print -quit) ]] || fail 'analysis staged files'
api "$item" -X PUT --data '{"excluded":false,"reviewed":true,"keepIndices":[],"nativeLanguages":""}' >/dev/null
job=$(post "analyses/$analysis/queue" "{\"fileIds\":[$file]}" | jq -er '.jobIds | select(length == 1) | .[0]')
post "jobs/$job/cancel" '{}' >/dev/null
api state | jq -e '.stats.cancelled == 1 and .stats.running == 0' >/dev/null
post "jobs/$job/retry" '{}' >/dev/null
api state | jq -e '.stats.queued == 1' >/dev/null

# The initial invalidation ensures subscription before the resume request.
exec {events}< <(exec "${public[@]}" -fN --config "$curl_conf" --max-time 120 "$base/api/events")
events_pid=$!
read -r -t 10 line <&"$events"
[[ $line == 'data: changed' ]] || fail 'missing initial event'
post workers/worker-1/pause '{"paused":false}' >/dev/null
finished=false
while read -r -t 120 line <&"$events"; do
  [[ $line == 'data: changed' ]] || continue
  status=$(api state | jq -r '.recent[0].status')
  case "$status" in
    succeeded) finished=true; break ;;
    failed|cancelled) fail "job $status" ;;
  esac
done
$finished || fail 'stream ended before completion'
kill "$events_pid" 2>/dev/null || true
wait "$events_pid" 2>/dev/null || true
unset events_pid
exec {events}<&-

mapfile -d '' -t outputs < <(find "$STAGING_PATH/results" -type f -print0)
(( ${#outputs[@]} == 1 )) || fail 'expected exactly one staged file'
output=${outputs[0]}
output_sha=$(sha "$output")
ffprobe -v error -show_streams -of json "$output" | jq -e '
  [.streams[] | [.codec_name, .channels]] == [["h264",null],["pcm_s16le",6],["aac",2]]' >/dev/null
api "jobs/$job/report" > "$root/report.json"
jq -e --arg source "$original" --arg output "$output_sha" '
  .status == "succeeded" and (.attempts | length) == 1 and .attempts[0].available and
  (.attempts[0].server | length) > 0 and (.artifacts | length) == 1 and
  (.artifacts[0] | .decision == "verified" and .sourceSHA256 == $source and .outputSHA256 == $output)' "$root/report.json" >/dev/null

# Locate the pending replacement and exercise authenticated comparison and media serving.
artifact_id=$(jq -er '.artifacts[0].id' "$root/report.json")
before_bytes=$(stat -c %s "$input")
after_bytes=$(stat -c %s "$output")
api state | jq -e '.pendingReplacements == 1' >/dev/null
replacements=$(api replacements)
jq -e --argjson id "$artifact_id" --argjson job "$job" --arg before "$before_bytes" --arg after "$after_bytes" '
  .total == 1 and (.items | length) == 1 and
  (.items[0] | .artifactId == $id and .jobId == $job and .path == "test.mkv" and .beforeBytes == ($before | tonumber) and .afterBytes == ($after | tonumber))' \
  >/dev/null <<<"$replacements"
compare=$(post "replacements/$artifact_id/compare" '{}')
handle=$(jq -er '.handle' <<<"$compare")
jq -e '.path == "test.mkv" and .quality.copied == true and .quality.count == 0 and .quality.version == 1 and (.quality.digest | length) == 64 and (.findings | length) > 0' >/dev/null <<<"$compare"
api "replacements/$artifact_id/$handle/frames?page=1&limit=50" | jq -e '.total == 0 and .items == []' >/dev/null
for side in source result; do
  if [[ $side == source ]]; then local_file=$input; else local_file=$output; fi
  check_media_side "$artifact_id" "$handle" "$side" "$local_file"
done
for side in source result; do
  code=$(anon_code GET "$base/api/replacements/$artifact_id/$handle/$side")
  [[ $code == 401 ]] || fail "anonymous $side media returned $code"
done
preview_body=$(jq -nc --argjson id "$artifact_id" '{action:"install",artifactIds:[$id]}')
code=$(api_code POST changes/preview "$preview_body")
[[ $code == 400 ]] || fail "generic install preview returned $code, expected 400"
blocked=$(jq -r '.blocked' <<<"$compare")
if [[ $ENABLE_REPLACEMENT == true ]]; then
  [[ -z $blocked ]] || fail "unexpected install blocker in writable mode: $blocked"
else
  [[ -n $blocked ]] || fail 'read-only mode did not disclose an install blocker'
  replacements=$(api replacements)
  jq -e '.items[0].blocked != ""' >/dev/null <<<"$replacements" || fail 'read-only inbox did not disclose blocker'
  body=$(jq -nc --arg handle "$handle" '{handle:$handle,attested:true}')
  code=$(api_code POST "replacements/$artifact_id/preview" "$body")
  [[ $code == 403 || $code == 409 ]] || fail "read-only attested preview returned $code"
fi

last_seen=$(api state | jq -er '.workers[0].lastSeen')
"${compose[@]}" stop
up
await_json state "$worker and .workers[0].lastSeen > $last_seen"
for side in source result; do
  code=$(url_code GET "$base/api/replacements/$artifact_id/$handle/$side")
  [[ $code == 409 ]] || fail "stale $side media returned $code after restart"
done
fresh=$(post "replacements/$artifact_id/compare" '{}')
fresh_handle=$(jq -er '.handle' <<<"$fresh")
[[ $fresh_handle != "$handle" ]] || fail 'comparison handle reused after restart'
jq -e '.quality.copied == true and .quality.count == 0 and (.findings | length) > 0' >/dev/null <<<"$fresh"
api "jobs/$job/report" | cmp - "$root/report.json"
[[ $(sha "$input") == "$original" ]] || fail 'source hash changed'
[[ $(sha "$output") == "$output_sha" ]] || fail 'staged output hash changed'

if [[ $mode == --interactive* ]]; then
  media_prefix=$MEDIA_PATH
  if [[ $mode == --interactive-writable ]]; then media_prefix=/media; fi
  run_media ffmpeg -nostdin -v error -itsoffset 0.2 \
    -f lavfi -i 'testsrc2=size=320x192:rate=15:duration=6,noise=alls=25:allf=t' \
    -f lavfi -i 'sine=duration=6' \
    -c:v libx264 -preset ultrafast -c:a aac -ac 2 -metadata:s:a:0 language=eng \
    "$media_prefix/dips.mp4"
  srt=$'1\n00:00:00,500 --> 00:00:01,500\nHola\n'
  if [[ $mode == --interactive-writable ]]; then
    printf '%s' "$srt" | "${compose[@]}" exec -T server sh -c 'cat > /media/.conduit-smoke-removed.srt'
    srt_path=/media/.conduit-smoke-removed.srt
  else
    srt_path=$root/removed.srt
    printf '%s' "$srt" > "$srt_path"
  fi
  run_media ffmpeg -nostdin -v error \
    -f lavfi -i 'testsrc2=size=320x180:rate=24:duration=4' \
    -f lavfi -i 'sine=duration=4' \
    -i "$srt_path" -map 0:v -map 1:a -map 2:s \
    -c:v libx264 -preset ultrafast -c:a pcm_s16le -ac 6 -c:s srt \
    -metadata:s:a:0 language=eng -metadata:s:s:0 language=spa -disposition:s:0 0 \
    "$media_prefix/removed.mkv"
  if [[ $mode == --interactive-writable ]]; then
    "${compose[@]}" exec -T server rm -f /media/.conduit-smoke-removed.srt
  else
    rm -f "$srt_path"
  fi
  run_media ffmpeg -nostdin -v error \
    -f lavfi -i 'testsrc2=size=320x180:rate=24:duration=4' \
    -f lavfi -i 'sine=duration=4' \
    -c:v libx265 -preset ultrafast -x265-params log-level=error \
    -c:a pcm_s16le -ac 6 -metadata:s:a:0 language=eng \
    "$media_prefix/offline.mkv"
  run_media ffmpeg -nostdin -v error \
    -f lavfi -i 'testsrc2=size=320x192:rate=15:duration=6,noise=alls=25:allf=t' \
    -f lavfi -i 'sine=duration=6' \
    -c:v libx264 -preset ultrafast -crf 12 -c:a "$audio_codec" -ac 2 \
    -metadata:s:a:0 language=eng \
    "$media_prefix/audio.mp4"
  ffprobe -v error -show_streams -of json "$MEDIA_PATH/dips.mp4" | jq -e '
    [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] == [["video","h264",0],["audio","aac",2]]' >/dev/null
  dips_source_offset=$(video_offset "$MEDIA_PATH/dips.mp4")
  dips_offset_fixture=false
  if ! awk -v x="$dips_source_offset" 'BEGIN { exit !(x > 0.05) }'; then
    dips_offset_fixture=true
    run_media ffmpeg -nostdin -v error -itsoffset 0.2 \
      -f lavfi -i 'testsrc2=size=320x192:rate=15:duration=6,noise=alls=25:allf=t' \
      -f lavfi -i 'sine=duration=6' \
      -c:v libx264 -preset ultrafast -c:a aac -ac 2 -metadata:s:a:0 language=eng \
      "$media_prefix/dips-offset.mkv"
    ffprobe -v error -show_streams -of json "$MEDIA_PATH/dips-offset.mkv" | jq -e '
      [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] == [["video","h264",0],["audio","aac",2]]' >/dev/null
    awk -v x="$(video_offset "$MEDIA_PATH/dips-offset.mkv")" 'BEGIN { exit !(x > 0.05) }' ||
      fail 'MKV audio-leading offset fixture lost its video delay'
  fi
  ffprobe -v error -show_streams -of json "$MEDIA_PATH/removed.mkv" | jq -e '
    [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] == [["video","h264",0],["audio","pcm_s16le",6],["subtitle","subrip",0]] and
    (.streams[2].tags.language == "spa") and (.streams[2].disposition.default == 0 and .streams[2].disposition.forced == 0 and .streams[2].disposition.original == 0)' >/dev/null
  ffprobe -v error -show_streams -of json "$MEDIA_PATH/offline.mkv" | jq -e '
    [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] == [["video","hevc",0],["audio","pcm_s16le",6]]' >/dev/null
  ffprobe -v error -show_streams -of json "$MEDIA_PATH/audio.mp4" | jq -e --arg codec "$audio_codec" '
    [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] == [["video","h264",0],["audio",$codec,2]]' >/dev/null
  profiles='[{"field":"always","codec":"libx264","preset":"veryfast","crf":49,"gop":15,"depth":8}]'
  video_config=$(jq -nc --arg profiles "$profiles" '{container:"mp4",videoProfiles:$profiles,smaller:"true",meanSSIM:"0.1",worstSSIM:"0.1",fallback:"fail"}')
  removed_config=$(jq -nc '{stereoMix:"true",subtitleMode:"none"}')
  offline_config=$(jq -nc '{stereoMix:"true"}')
  automatic_workflow 'Smoke dips' dips.mp4 dips "$video_config"
  if $dips_offset_fixture; then
    mkv_video_config=$(jq -nc --arg profiles "$profiles" '{container:"mkv",videoProfiles:$profiles,smaller:"true",meanSSIM:"0.1",worstSSIM:"0.1",fallback:"fail"}')
    automatic_workflow 'Smoke dips offset' dips-offset.mkv dips_offset "$mkv_video_config"
  fi
  automatic_workflow 'Smoke removed' removed.mkv removed "$removed_config"
  automatic_workflow 'Smoke offline' offline.mkv offline "$offline_config"
  automatic_workflow 'Smoke audio' audio.mp4 audio "$video_config"
  scan_names=(dips.mp4 removed.mkv offline.mkv audio.mp4)
  if $dips_offset_fixture; then scan_names+=(dips-offset.mkv); fi
  expected_files=$((1 + ${#scan_names[@]}))
  pending_expected=$expected_files
  post "libraries/$library/scan" '{}' >/dev/null
  await_json state ".libraries[0] | .fileCount == $expected_files and .lastScan > 0 and (.scanning | not) and .error == \"\"" 120
  api changes | jq -e '.total == 0' >/dev/null
  api replacements | jq -e --argjson id "$artifact_id" 'any(.items[]; .artifactId == $id and .path == "test.mkv")' >/dev/null
  for name in "${scan_names[@]}"; do
    wait_history_path "$name" 120
    job_id=$found_job_id
    artifact=$found_artifact_id
    staged="$STAGING_PATH/$found_artifact_path"
    report_file="$root/report-$name.json"
    api "jobs/$job_id/report" > "$report_file"
    jq -e --argjson id "$artifact" '.status == "succeeded" and (.artifacts | length) == 1 and .artifacts[0].id == $id' "$report_file" >/dev/null ||
      fail "report mismatch for $name"
    api replacements | jq -e --argjson id "$artifact" --arg path "$name" 'any(.items[]; .artifactId == $id and .path == $path)' >/dev/null ||
      fail "$name is not pending"
    api replacements | jq -e --argjson id "$artifact_id" 'any(.items[]; .artifactId == $id and .path == "test.mkv")' >/dev/null ||
      fail "earlier candidate disappeared while $name processed"
    api changes | jq -e '.total == 0' >/dev/null || fail "changes started while $name processed"
    [[ -f $staged ]] || fail "missing staged output for $name"
    [[ $(sha "$MEDIA_PATH/$name") == $(jq -r '.artifacts[0].sourceSHA256' "$report_file") ]] || fail "$name source hash mismatch"
    [[ $(sha "$staged") == $(jq -r '.artifacts[0].outputSHA256' "$report_file") ]] || fail "$name output hash mismatch"
    case "$name" in
      dips.mp4|dips-offset.mkv)
        source_file="$MEDIA_PATH/$name"
        source_offset=$(video_offset "$source_file")
        require_offset=false
        if [[ $name == dips-offset.mkv || $dips_offset_fixture == false ]]; then require_offset=true; fi
        jq -e '.artifacts[0].decision == "verified" and any(.artifacts[0].report[]; .kind == "quality" and .status == "pass" and .reason == "Measured replacement quality" and .data.copied == false and .data.count > 50)' "$report_file" >/dev/null ||
          fail "$name did not record measured dips"
        cmp_json=$(post "replacements/$artifact/compare" '{}')
        handle=$(jq -er '.handle' <<<"$cmp_json")
        qcount=$(jq -er '.quality.count' <<<"$cmp_json")
        if $require_offset; then
          jq -e '.quality.copied == false and .quality.version == 1 and (.quality.digest | length) == 64 and .quality.count > 50 and .quality.mean >= 0.1 and .quality.worst.score >= 0.1 and .sourceOffset > 0.05 and .resultOffset > 0.05' >/dev/null <<<"$cmp_json" ||
            fail "$name comparison quality or offset invalid"
        else
          jq -e '.quality.copied == false and .quality.version == 1 and (.quality.digest | length) == 64 and .quality.count > 50 and .quality.mean >= 0.1 and .quality.worst.score >= 0.1' >/dev/null <<<"$cmp_json" ||
            fail "$name comparison quality invalid"
        fi
        awk -v a="$(jq -er '.sourceOffset' <<<"$cmp_json")" -v b="$source_offset" 'BEGIN { d = a - b; if (d < 0) d = -d; exit !(d < 0.01) }' ||
          fail "$name server offset does not match decoded PTS"
        frames=$(api "replacements/$artifact/$handle/frames?page=1&limit=200")
        jq -e --argjson n "$qcount" '.total == $n and (.items | length) == $n and ([.items[].ordinal] == ([.items[].ordinal] | sort)) and (([.items[].ordinal] | unique | length) == $n) and all(.items[]; .score < 0.8)' >/dev/null <<<"$frames" ||
          fail "$name frame page total or order invalid"
        ffprobe -v error -select_streams V:0 -show_entries frame=pts_time -of default=nw=1:nk=1 "$source_file" > "$root/dips-pts.txt"
        jq -r '.items[] | [.ordinal, .time] | @tsv' <<<"$frames" > "$root/dips-frames.tsv"
        awk -F'\t' 'FNR==NR { pts[NR-1] = $1 + 0; next } { o = $1 + 0; t = $2 + 0; if (!(o in pts)) exit 1; d = t - (pts[o] - pts[0]); if (d < 0) d = -d; if (d > 0.002) exit 2 }' "$root/dips-pts.txt" "$root/dips-frames.tsv" ||
          fail "$name frame times do not match decoded video PTS"
        jq -e --argjson o "$(jq -er '.quality.worst.ordinal' <<<"$cmp_json")" --argjson t "$(jq -er '.quality.worst.time' <<<"$cmp_json")" '
          any(.items[]; .ordinal == $o and ((.time - $t) | if . < 0 then -. else . end) < 0.0005)' >/dev/null <<<"$frames" ||
          fail "$name worst frame is missing from measured pages"
        ;;
      removed.mkv)
        jq -e --argjson id "$artifact" '
          .artifacts[0].id == $id and .artifacts[0].decision == "review" and
          ([.artifacts[0].report[] | select(.kind == "quality" and .status == "pass" and .reason == "Measured replacement quality" and .data.copied == true)] | length) == 1 and
          ([.artifacts[0].report[] | select(.kind == "streams" and .status == "pass" and .reason == "Stream selection and metadata")] as $s |
            ($s | length) == 1 and
            ([$s[0].data.tracks[] | select(.action == "drop") | .index] == [2]) and
            any($s[0].data.tracks[]; .kind == "audio" and .action == "copy" and .before.codec == "pcm_s16le" and .before.channels == 6 and .after.codec == "pcm_s16le" and .after.channels == 6) and
            any($s[0].data.tracks[]; .kind == "audio" and .action == "mix" and .after.codec == "aac" and .after.channels == 2))
        ' "$report_file" >/dev/null || fail 'removed.mkv decision or track mapping invalid'
        ;;
      offline.mkv)
        jq -e --argjson id "$artifact" '
          .artifacts[0].id == $id and .artifacts[0].decision == "verified" and
          any(.artifacts[0].report[]; .kind == "quality" and .status == "pass" and .reason == "Measured replacement quality" and .data.copied == true)
        ' "$report_file" >/dev/null || fail 'offline.mkv decision invalid'
        ffprobe -v error -show_streams -of json "$staged" | jq -e '
          [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] == [["video","hevc",0],["audio","pcm_s16le",6],["audio","aac",2]]' >/dev/null ||
          fail 'offline.mkv output streams invalid'
        ;;
      audio.mp4)
        jq -e --argjson id "$artifact" '.artifacts[0].id == $id and .artifacts[0].decision == "verified"' "$report_file" >/dev/null ||
          fail 'audio.mp4 decision invalid'
        ffprobe -v error -show_streams -of json "$staged" | jq -e --arg codec "$audio_codec" '
          [.streams[] | [.codec_type, .codec_name, (.channels // 0)]] as $s |
          any($s[]; .[0] == "video" and .[1] == "h264") and ([$s[] | select(.[0] == "audio")] == [["audio", $codec, 2]])' >/dev/null ||
          fail 'audio.mp4 output lost the expected audio track'
        [[ $(stat -c %s "$staged") -lt $(stat -c %s "$MEDIA_PATH/audio.mp4") ]] || fail 'audio.mp4 result did not shrink'
        ffmpeg -nostdin -v info -i "$staged" -map 0:a:0 -af volumedetect -f null - > "$root/audio-decode-$name.log" 2>&1 ||
          fail 'audio.mp4 local decode failed'
        maxvol=$(sed -n 's/.*max_volume: \(.*\) dB.*/\1/p' "$root/audio-decode-$name.log")
        maxvol=${maxvol%%$'\n'*}
        [[ -n $maxvol && $maxvol != -inf ]] || fail 'audio.mp4 decoded no audible audio'
        awk -v v="$maxvol" 'BEGIN { exit !(v < 0 && v > -60) }' || fail 'audio.mp4 decoded audio level invalid'
        ;;
    esac
  done
  api state | jq -e --argjson expected "$pending_expected" '.pendingReplacements == $expected' >/dev/null ||
    fail "expected $pending_expected pending replacements"
  api changes | jq -e '.total == 0' >/dev/null || fail 'interactive fixture reserved or installed a change'
  api replacements | jq -e --argjson id "$artifact_id" 'any(.items[]; .artifactId == $id and .path == "test.mkv")' >/dev/null ||
    fail 'verified control candidate is no longer pending'
  api "jobs/$job/report" | cmp - "$root/report.json"
  [[ $(sha "$input") == "$original" ]] || fail 'control source changed'
  printf 'Audio fixture codec: %s. Confirm Chromium plays the picture but not this audio; rerun with SMOKE_AUDIO_CODEC=eac3 or alac if Chromium decodes it.\n' "$audio_codec"
fi

echo 'Smoke passed: verified surround and stereo, persisted report, original intact.'

if [[ $mode == --interactive* ]]; then
  go build -o "$root/proxy" ./scripts/smokeproxy
  exec {ready}< <(exec "$root/proxy" "$root")
  proxy_pid=$!
  read -r -t 10 line <&"$ready" && [[ $line == ready ]] || fail 'proxy startup failed'
  exec {ready}<&-
  printf 'Fixture: %s\nSingle-use browser URL file: %s/bootstrap.url\nEnter logout to end browser access, stop to tear down.\n' "$root" "$root"
  while read -r command; do
    case "$command" in
      logout) kill -USR1 "$proxy_pid" ;;
      stop) break ;;
      *) echo 'Expected logout or stop' ;;
    esac
  done
fi
