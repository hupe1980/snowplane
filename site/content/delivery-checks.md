+++
title = "Verify a delivery revision"
description = "Run a read-only downstream check for an approved Database, Schema or Warehouse revision with kubectl and jq."
weight = 145
[extra]
group = "Integrate"
+++

Use a trusted pipeline for downstream checks. Events can repeat. A resource name can be reused. A Ready condition alone cannot prove that a new object was created, an application was deployed or a viewer can use it.

## Pin the reviewed revision

For Database, Schema or Warehouse, save the following shape as `approved.json` in the protected delivery system. Fill it from an independently reviewed request, including the exact quoted identifier in `status.binding.identifier`. Use `Adopt` only for an intentional adoption review.

```json
{
  "uid": "reviewed-schema-uid",
  "generation": 2,
  "origin": "Create",
  "providerUID": "reviewed-provider-uid",
  "providerGeneration": 3,
  "credentialVersion": "REPLACE_WITH_VERIFIED_REVISION",
  "account": "REPLACE_LOCATOR",
  "region": "AWS_EU_CENTRAL_1",
  "identifier": "\"PRODUCT\".\"ORDERS\"",
  "suite": "schema-read-v1"
}
```

Copy `credentialVersion` from the verified ProviderConfig status during approval. The value is an opaque identifier derived from Secret metadata, or `workload-identity` for a provider without a Secret. The object’s `status.source.credentialVersion` must match. A Secret edit invalidates the approval even if the provider generation stays the same. Wait for fresh observations and review the new revision. Never store credential values here.

Run the following from the matching Snowplane checkout with Bash, kubectl and jq. Grant the reviewer only `get` on the two named resources. For a local provider, use the [local reviewer Role](https://github.com/hupe1980/snowplane/blob/main/config/rbac/local-review-example.yaml) and read both objects in `orders-test`. For a delegated provider, the [example Roles](https://github.com/hupe1980/snowplane/blob/main/config/rbac/orders-example.yaml) separate author and reviewer permissions. No Secret, status write, Job creation or provider credential is required.

```sh
set -euo pipefail
resource=$(kubectl -n orders get schema orders -o json --request-timeout=10s)
provider=$(kubectl -n platform get providerconfig orders -o json --request-timeout=10s)
printf '%s\n' "$resource" "$provider" |
  jq -cse --argjson expected "$(cat approved.json)" -f hack/check-delivery.jq
```

The check emits one stable review key only when the managed binding, provider, current conditions and comparison match. A failed read, missing match or nonzero exit stops promotion. A repeat with the same key can repeat a read-only check. Deduplicate release decisions in the trusted pipeline using the key and the environment. Keep separate evidence for tests, approvals, builds and viewer access.

## Keep the controller independent

This check reads two snapshots. It cannot provide an atomic decision or authorize a later write. Verify access, current policy and the target again immediately before promotion. Give any external test its own constrained identity, timeout and cleanup. Snowplane never waits on these jobs to finish deletion. See [Argo CD](@/gitops-argocd.md), [Flux](@/gitops-flux.md) and [Streamlit checks](@/streamlit.md).
