#!/usr/bin/env bash
# Build the release once on a protected runner, without registry access.
set -euo pipefail

tag=${1:?version}
revision=${2:?source revision}
go run ./hack/verify-release tag "$tag" "$revision"
[[ "$(git rev-parse HEAD)" == "$revision" ]]
[[ -z "$(git status --porcelain)" ]]
binaries=$(mktemp -d "$RUNNER_TEMP/tfimport.XXXXXX")
for os in linux darwin; do
  for arch in amd64 arm64; do
    binary="$binaries/tfimport-$os-$arch"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=true -ldflags="-s -w" \
      -o "$binary" ./cmd/tfimport
    metadata=$(go version -m "$binary")
    grep -Fq "GOOS=$os" <<< "$metadata"
    grep -Fq "GOARCH=$arch" <<< "$metadata"
    grep -Fq "vcs.revision=$revision" <<< "$metadata"
    grep -Fq "vcs.modified=false" <<< "$metadata"
  done
done
mkdir dist
mv "$binaries"/tfimport-* dist/

docker buildx build --tag "ghcr.io/hupe1980/snowplane:$tag" --platform linux/amd64,linux/arm64 \
  --build-arg "VERSION=$tag" --build-arg "REVISION=$revision" \
  --provenance=false --sbom=false --output type=oci,dest=dist/manager.oci.tar .
image="oci-archive:dist/manager.oci.tar"
skopeo inspect --raw "$image" > dist/image-index.json
digest="sha256:$(sha256sum dist/image-index.json | cut -d' ' -f1)"
for arch in amd64 arm64; do
  local_name="snowplane-candidate:$arch"
  skopeo --override-os linux --override-arch "$arch" copy "$image" "docker-daemon:$local_name"
  docker run --rm --network none --platform "linux/$arch" "$local_name" --version > "dist/manager-linux-$arch.version"
done
go run ./hack/verify-release stage "$tag" "$revision" dist "$digest"
echo "digest=$digest" >> "$GITHUB_OUTPUT"
