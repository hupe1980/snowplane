#!/usr/bin/env bash
# Install the staged bytes into a fresh, disposable cluster. No external provider.
set -euo pipefail
tag=${1:?version}
revision=${2:?source revision}
digest=${3:?OCI index digest}
image="ghcr.io/hupe1980/snowplane@$digest"
go run ./hack/verify-release verify "$tag" "$revision" dist "$digest"
(cd dist && sha256sum --check checksums.txt)
skopeo inspect --raw oci-archive:dist/manager.oci.tar | cmp - dist/image-index.json
cluster="release-${GITHUB_RUN_ID:?}-${GITHUB_RUN_ATTEMPT:?}"
export KUBECONFIG="$RUNNER_TEMP/consumer.kubeconfig"
trap 'kind delete cluster --name "$cluster"' EXIT
kind create cluster --name "$cluster" --image kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0 --wait 120s
# Preserve the staged manifest list, including its non-native architecture.
# ctr discards a top-level index unless it is named. With BuildKit's
# wrapper layout, --digests imports the nested index under its own digest.
import_args=(--all-platforms --digests --base-name ghcr.io/hupe1980/snowplane)
if tar -xOf dist/manager.oci.tar index.json | cmp -s - dist/image-index.json; then
  import_args+=(--index-name "$image")
fi
docker exec -i "$cluster-control-plane" ctr -n k8s.io images import "${import_args[@]}" - < dist/manager.oci.tar
docker exec "$cluster-control-plane" ctr -n k8s.io images ls |
  awk -v ref="$image" -v hash="$digest" '$1 == ref && $3 == hash { found = 1 } END { exit !found }'
helm install snowplane "dist/snowplane-${tag#v}.tgz" --namespace snowplane-system \
  --create-namespace --wait --timeout 5m
actual=$(kubectl -n snowplane-system get deployment snowplane -o jsonpath='{.spec.template.spec.containers[0].image}')
[[ "$actual" == "$image" ]]
[[ "$(kubectl -n snowplane-system exec deployment/snowplane -- /manager --version)" == "snowplane $tag $revision" ]]
