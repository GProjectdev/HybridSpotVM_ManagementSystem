#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
repository="${IMAGE_REPOSITORY:-docker.io/jeongseungjun/hybrid-spot-vm-system}"
tag="${IMAGE_TAG:-v7.0}"
revision="$(git -c safe.directory="$PWD" rev-parse HEAD)"
out="${RELEASE_OUTPUT:?Set RELEASE_OUTPUT to an audit directory}"
mkdir -p "$out"
context=$(mktemp -d "$out/build-context.XXXXXX")
# Export committed build inputs only. Untracked validation data and credentials
# must never enter a container build context.
git -c safe.directory="$PWD" archive HEAD Dockerfile.v7 go.mod go.sum cmd internal | tar -x -C "$context"
components=(training-run-controller training-capacity-controller training-transition-controller training-run-checkpoint-coordinator training-runtime-controller training-execution-gate public-cloud-vm-collector spot-watcher)
for component in "${components[@]}"; do
 buildah bud --layers --platform linux/amd64 -f "$context/Dockerfile.v7" \
  --build-arg "COMPONENT=$component" --label "org.opencontainers.image.revision=$revision" \
  --label "org.opencontainers.image.version=$tag" -t "$repository:$component-$tag" "$context"
done
buildah tag "$repository:training-run-controller-$tag" "$repository:$tag"
if [[ "${PUSH_IMAGES:-0}" == 1 ]]; then
 for component in "${components[@]}"; do
  buildah push --digestfile "$out/$component.digest" "$repository:$component-$tag" "docker://$repository:$component-$tag"
 done
 buildah push --digestfile "$out/default.digest" "$repository:$tag" "docker://$repository:$tag"
fi
printf '%s\n' "$revision" > "$out/revision.txt"
