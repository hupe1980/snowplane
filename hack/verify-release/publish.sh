#!/usr/bin/env bash
# Run only in the protected publishing job. Do not rebuild any artifact here.
set -euo pipefail
tag=${1:?version}
revision=${2:?source revision}
digest=${3:?OCI index digest}
repository=ghcr.io/hupe1980/snowplane
[[ "$GITHUB_REPOSITORY" == "hupe1980/snowplane" && "$GITHUB_REF" == "refs/tags/$tag" ]]
[[ "$(git rev-parse HEAD)" == "$revision" ]]
[[ "$(git rev-parse "refs/tags/$tag^{commit}")" == "$revision" ]]
gh attestation verify dist/inventory.json --repo "$GITHUB_REPOSITORY" \
  --signer-workflow "$GITHUB_REPOSITORY/.github/workflows/release.yml" --source-digest "$revision"
go run ./hack/verify-release verify "$tag" "$revision" dist "$digest"
skopeo inspect --raw oci-archive:dist/manager.oci.tar | cmp - dist/image-index.json
(cd dist && sha256sum --check checksums.txt)
# Never overwrite a release. A failed draft requires explicit review before retry.
if gh release view "$tag" >/dev/null 2>&1; then
  echo 'Release or draft already exists. Refusing replacement.' >&2
  exit 1
fi
printf '%s' "$GH_TOKEN" | skopeo login --username "$GITHUB_ACTOR" --password-stdin ghcr.io
target="docker://$repository:$tag"
if skopeo inspect --raw "$target" > "$RUNNER_TEMP/remote-index" 2> "$RUNNER_TEMP/lookup-error"; then
  cmp "$RUNNER_TEMP/remote-index" dist/image-index.json
else
  grep -Eiq 'manifest unknown|name unknown' "$RUNNER_TEMP/lookup-error" || exit 1
  skopeo copy --all --preserve-digests oci-archive:dist/manager.oci.tar "$target"
fi
skopeo inspect --raw "$target" | cmp - dist/image-index.json
source_url="https://github.com/$GITHUB_REPOSITORY/blob/$tag"
gh release create "$tag" --verify-tag --draft --prerelease --title "$tag" \
  --notes "Review the [changelog]($source_url/CHANGELOG.md) and [upgrade guide]($source_url/site/content/upgrade.md) before upgrading.

[Install the digest-pinned chart]($source_url/site/content/helm-chart.md). Check support.json for unverified or unsupported operations. This prerelease makes no live Snowflake certification claim.

Source $revision
Image $repository@$digest"
gh release upload "$tag" dist/*
# Re-read all draft assets and compare them before making the release public.
gh release download "$tag" --dir "$RUNNER_TEMP/roundtrip"
diff -rq dist "$RUNNER_TEMP/roundtrip"
gh release edit "$tag" --draft=false --prerelease
