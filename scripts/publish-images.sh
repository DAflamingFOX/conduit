#!/usr/bin/env bash
set -euo pipefail

[[ "$GITHUB_REF" == refs/heads/main && "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ ]]
case "$GITHUB_EVENT_NAME" in
  push) VERSION='' ;;
  workflow_dispatch) [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] ;;
  *) exit 1 ;;
esac

# Buildx emits the original manifest bytes without a trailing newline.
digest() {
  docker buildx imagetools inspect --raw "$1" | sha256sum | awk '{print "sha256:" $1}'
}

tag="sha-$GITHUB_SHA"
declare -A pair
for role in server worker; do
  image="docker.io/$DOCKERHUB_NAMESPACE/conduit-$role"
  if [[ -z "$VERSION" ]]; then
    docker buildx imagetools create -t "$image:$tag" "$image:$tag-amd64" "$image:$tag-arm64"
  fi
  hash=$(digest "$image:$tag")
  ref="$image@$hash"
  docker buildx imagetools inspect --raw "$ref" | jq -e '
    [.manifests[].platform | .os + "/" + .architecture] | sort == ["linux/amd64", "linux/arm64"]'
  docker buildx imagetools inspect --format '{{json .Image}}' "$ref" | jq -e --arg sha "$GITHUB_SHA" '
    ([.[] | .os + "/" + .architecture] | sort == ["linux/amd64", "linux/arm64"]) and
    all(.[]; .config.Labels["org.opencontainers.image.revision"] == $sha)'
  pair[$role]=$ref
done

jq -n --arg revision "$GITHUB_SHA" --arg server "${pair[server]}" --arg worker "${pair[worker]}" \
  '{revision:$revision, server:$server, worker:$worker}' > conduit-images.json

if [[ -n "$VERSION" ]]; then
  # Never substitute a rebuilt or retagged pair for the successful push artifact.
  cmp "$RUNNER_TEMP/tested/conduit-images.json" conduit-images.json
  missing=()
  for ref in "${pair[@]}"; do
    alias="${ref%@*}:$VERSION"
    if current=$(digest "$alias" 2> "$RUNNER_TEMP/inspect-error"); then
      if [[ "$current" != "${ref#*@}" ]]; then
        echo "Refusing to overwrite $alias" >&2
        exit 1
      fi
    elif grep -Fq "$alias: not found" "$RUNNER_TEMP/inspect-error"; then
      missing+=("$ref")
    else
      cat "$RUNNER_TEMP/inspect-error" >&2
      exit 1
    fi
  done
  [[ "$(gh api "repos/$GITHUB_REPOSITORY/commits/main" --jq .sha)" == "$GITHUB_SHA" ]]
  for ref in "${missing[@]}"; do
    docker buildx imagetools create -t "${ref%@*}:$VERSION" "$ref"
  done
  for role in server worker; do
    image="docker.io/$DOCKERHUB_NAMESPACE/conduit-$role"
    docker buildx imagetools create -t "$image:stable" "${pair[$role]}"
  done
  for ref in "${pair[@]}"; do
    [[ "$(digest "${ref%@*}:$VERSION")" == "${ref#*@}" ]]
  done
  for role in server worker; do
    image="docker.io/$DOCKERHUB_NAMESPACE/conduit-$role"
    [[ "$(digest "$image:stable")" == "${pair[$role]#*@}" ]]
  done
else
  # Advance latest only after both verified platform pairs are assembled.
  for role in server worker; do
    image="docker.io/$DOCKERHUB_NAMESPACE/conduit-$role"
    docker buildx imagetools create -t "$image:latest" "${pair[$role]}"
  done
  for role in server worker; do
    image="docker.io/$DOCKERHUB_NAMESPACE/conduit-$role"
    [[ "$(digest "$image:latest")" == "${pair[$role]#*@}" ]]
  done
fi

printf 'Verified `%s`\n\n```json\n%s\n```\n' "${VERSION:-$tag}" "$(<conduit-images.json)" >> "$GITHUB_STEP_SUMMARY"
