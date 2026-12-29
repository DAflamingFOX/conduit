#!/usr/bin/env bash
set +x
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."

mode=${1:-}
case "$mode" in
  ''|--prebuilt|--interactive|--interactive-writable) ;;
  *) echo 'Usage: bash scripts/smoke-compose.sh [--prebuilt|--interactive|--interactive-writable]' >&2; exit 2 ;;
esac
(( $# <= 1 )) || exit 2
unset COMPOSE_ENV_FILES COMPOSE_FILE COMPOSE_PROFILES
export COMPOSE_DISABLE_ENV_FILE=1
export BIND_ADDRESS=127.0.0.1 PORT=18649 ADMIN_USERS=pilot WORKER_ID=worker-1 WORKER_NAME=Smoke
export SERVER_MEDIA_MODE=ro ENABLE_REPLACEMENT=false
export MEDIA_CHECK_PATH='' MEDIA_CHECK_SHA256='' STAGING_CHECK_SHA256=''
export CONDUIT_USER="$(id -u):$(id -g)"
if [[ $(docker info --format '{{json .SecurityOptions}}') == *rootless* ]]; then
  export CONDUIT_USER=0:0
fi
if [[ $mode == --prebuilt ]]; then
  export SERVER_IMAGE=${SERVER_IMAGE:-${DOCKERHUB_NAMESPACE:-daflamingfox}/conduit-server:${CONDUIT_TAG:-local}}
  export WORKER_IMAGE=${WORKER_IMAGE:-${DOCKERHUB_NAMESPACE:-daflamingfox}/conduit-worker:${CONDUIT_TAG:-local}}
else
  export CONDUIT_TAG=local SERVER_IMAGE=conduit-server:local WORKER_IMAGE=conduit-worker:local
fi

fail() { echo "Smoke failed: $*" >&2; exit 1; }
if (exec 3<>/dev/tcp/127.0.0.1/18649) 2>/dev/null; then fail 'backend port occupied'; fi
root=$(mktemp -d)
export COMPOSE_PROJECT_NAME="conduit-smoke-$(openssl rand -hex 8)"
export MEDIA_PATH=$root/media STAGING_PATH=$root/staging CONFIG_PATH=$root/config AUTH_PATH=$root/auth
export ADMIN_PROXY_TOKEN_PATH=$root/proxy-token
compose=(docker compose --env-file /dev/null -f compose.yaml)
started=false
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
  rm -rf -- "$root" || exit 1
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
trap 'echo "Smoke command failed at line $LINENO" >&2' ERR
mkdir -p "$MEDIA_PATH" "$STAGING_PATH/incoming" "$CONFIG_PATH" "$AUTH_PATH"
openssl rand -hex 32 > "$ADMIN_PROXY_TOKEN_PATH"
printf 'header = "X-Conduit-Proxy-Token: %s"\nheader = "X-Conduit-User: pilot"\n' "$(<"$ADMIN_PROXY_TOKEN_PATH")" > "$root/curl.conf"
sha() { sha256sum "$1" | cut -d' ' -f1; }
if [[ $mode == --interactive-writable ]]; then
  export SERVER_MEDIA_MODE=rw ENABLE_REPLACEMENT=true MEDIA_CHECK_PATH=.conduit-volume
  openssl rand -hex 32 > "$MEDIA_PATH/$MEDIA_CHECK_PATH"
  openssl rand -hex 32 > "$STAGING_PATH/incoming/.conduit-volume"
  MEDIA_CHECK_SHA256=$(sha "$MEDIA_PATH/$MEDIA_CHECK_PATH")
  STAGING_CHECK_SHA256=$(sha "$STAGING_PATH/incoming/.conduit-volume")
fi
input=$MEDIA_PATH/test.mkv
generate=(ffmpeg -nostdin -v error -f lavfi -i testsrc2=size=320x180:rate=24:duration=4 -f lavfi -i sine=duration=4
  -c:v libx264 -preset ultrafast -c:a pcm_s16le -ac 6 -metadata:s:a:0 language=eng)
if [[ $mode != --interactive-writable ]]; then
  "${generate[@]}" "$input"
fi
if [[ $mode != --prebuilt ]]; then
  "${compose[@]}" -f compose.override.yaml build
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

base=http://127.0.0.1:18649
public=(curl -q -sS --noproxy '*' --max-time 10)
api() {
  local route=$1
  shift
  "${public[@]}" --fail-with-body --config "$root/curl.conf" -H 'Content-Type: application/json' "$base/api/$route" "$@"
}
post() { api "$1" --data "$2"; }
await_json() {
  local until=$((SECONDS + 60)) payload
  while (( SECONDS < until )); do
    payload=$(api "$1")
    if jq -e "$2" >/dev/null <<<"$payload"; then return; fi
    sleep 0.5
  done
  fail "timed out awaiting $1: $2"
}
worker='any(.workers[]; .id == "worker-1" and .online and (.capabilities | contains(["conduit.safety.v1","media.render.v3"])))'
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
exec {events}< <(exec "${public[@]}" -fN --config "$root/curl.conf" --max-time 120 "$base/api/events")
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
ffprobe -v error -show_streams -of json "$output" | jq -e '
  [.streams[] | [.codec_name, .channels]] == [["h264",null],["pcm_s16le",6],["aac",2]]' >/dev/null
api "jobs/$job/report" > "$root/report.json"
jq -e --arg source "$original" --arg output "$(sha "$output")" '
  .status == "succeeded" and (.attempts | length) == 1 and .attempts[0].available and
  (.attempts[0].server | length) > 0 and (.artifacts | length) == 1 and
  (.artifacts[0] | .decision == "verified" and .sourceSHA256 == $source and .outputSHA256 == $output)' "$root/report.json" >/dev/null
last_seen=$(api state | jq -er '.workers[0].lastSeen')
"${compose[@]}" stop
up
await_json state "$worker and .workers[0].lastSeen > $last_seen"
api "jobs/$job/report" | cmp - "$root/report.json"
[[ $(sha "$input") == "$original" ]] || fail 'source hash changed'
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
