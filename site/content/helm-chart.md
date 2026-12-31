+++
title = "Helm chart"
description = "Install the chart, configure the controller, review Kubernetes permissions and upgrade Snowplane."
weight = 30
[extra]
group = "Get started"
+++

The chart in `charts/snowplane/` installs the CRDs, a controller Deployment, service account, RBAC, network policy, disruption budget and metrics Service. It leaves Snowflake credentials and ProviderConfigs to you.

## Installation

### Install a packaged release

Choose a [prerelease](https://github.com/hupe1980/snowplane/releases) with a packaged chart. Use the GitHub CLI, jq and shasum to verify the assets in a fresh directory. Check `support.json` for the operations verified on that revision. The packaged chart pins the controller by digest and includes the matching CRDs.

```sh
tag=v0.1.1
repo=hupe1980/snowplane
gh release download "$tag" --repo "$repo" --dir "$tag"
cd "$tag"
gh attestation verify inventory.json --repo "$repo" \
  --signer-workflow "$repo/.github/workflows/release.yml" --source-ref "refs/tags/$tag"
jq -r '.artifacts[] | "\(.digest | sub("^sha256:"; ""))  \(.name)"' inventory.json | shasum -a 256 -c -
```

Check the output before installing. Confirm the Kubernetes context and namespace.

```sh
helm install snowplane "snowplane-${tag#v}.tgz" \
  -n snowplane-system --create-namespace --wait --timeout 5m \
  --set watchNamespaces=snowplane-system
```

### Build from a checkout

For a local kind cluster named `kind`, run these commands from the repository root.

```bash
just docker-build
kind load docker-image ghcr.io/hupe1980/snowplane:dev
helm upgrade --install snowplane charts/snowplane \
  -n snowplane-system --create-namespace \
  --set image.tag=dev \
  --set watchNamespaces=snowplane-system \
  --wait --timeout 5m
kubectl rollout status deployment/snowplane -n snowplane-system
```

For a remote cluster, push to a registry your nodes can pull from. Set `image.repository` and pin `image.digest` to the complete digest, including `sha256:`. A digest takes precedence over `image.tag`. An empty tag falls back to the chart's `appVersion`.

Choose one [provider example](https://github.com/hupe1980/snowplane/tree/main/config/samples) and follow [Getting Started](@/getting-started.md). A healthy Deployment only establishes that the controller is running. Check the connection separately.

```bash
kubectl wait -n snowplane-system --for=condition=Ready providerconfig/default --timeout=2m
kubectl describe providerconfig/default -n snowplane-system
```

## Configuration

Use a values file for repeatable installations. To inspect every setting and preview how it affects the cluster, run these commands against your own `values.yaml`.

```bash
helm show values charts/snowplane
helm lint charts/snowplane -f values.yaml
helm template snowplane charts/snowplane -n snowplane-system -f values.yaml --include-crds
```

For lists represented by strings, write `watchNamespaces: "team-a,team-b"` in YAML. On the command line, escape Helm's comma separator with `--set-string 'watchNamespaces=team-a\,team-b'`. This also applies to the role allowlist, controller list and SQL denylist.

### Controller

| Value | Default | Effect |
| --- | --- | --- |
| `watchNamespaces` | empty | Watch all namespaces. Include provider, dependency and credential namespaces when scoping. |
| `controller.allowedRoles` | empty | No role allowlist. When set, applies to the provider role and `spec.useRole`. |
| `controller.enableAlphaResources` | `true` | Register alpha controllers. |
| `controller.disableControllers` | empty | Skip the named controllers, for example `internalstage,view`. |
| `controller.enableSQLStatement` | `false` | Enable arbitrary Snowflake SQL only after [restricting access](@/production-guide.md#sqlstatement-security). |
| `controller.sqlStatementDenylist` | empty | Comma-separated SQL keyword patterns for execute, observe and revert. |
| `controller.maxConcurrentReconciles` | `3` | Worker concurrency per controller. |
| `controller.requeueInterval` | `5m` | Periodic drift check interval. |
| `controller.snowflakeOpTimeout` | `60s` | Timeout for a Snowflake operation. |
| `rateLimit.qps` / `burst` | `10` / `20` | Reconciliations reaching provider resolution per controller and provider in this process. A pass can issue several statements. |
| `rateLimit.accountQps` / `accountBurst` | `50` / `100` | Aggregate across controllers in this process, keyed by provider namespace and name. |
| `circuitBreaker.threshold` / `resetTimeout` | `5` / `60s` | Failures before opening and delay before a probe. |
| `logging.level` / `development` | `info` / `false` | Log level and development output. |

### Deployment

- `replicaCount: 1` uses the Recreate strategy. Two or more replicas use rolling updates and require `leaderElection.enabled: true`. Additional replicas are standbys for reconciliation. The default disruption budget permits one unavailable pod. Setting `podDisruptionBudget.minAvailable` overrides `maxUnavailable`.
- `sharding.enabled: false` keeps all resources on one elected leader. For several active leaders see [horizontal scaling](@/production-guide.md#horizontal-scaling). Configure a distinct `leaderElectionID` for independently managed installations sharing a namespace.
- The default requests are `100m` CPU and `256Mi` memory, with limits of `500m` and `512Mi`. Tune `resources` from measurements. Use `affinity` or `topologySpreadConstraints` to separate replicas.
- The pod uses a read-only root filesystem, a non-root identity, dropped capabilities and runtime-default seccomp. Use `extraVolumes` and `extraVolumeMounts` for additional files.

### Metrics and health

The metrics listener and ClusterIP Service default to `8080`. Setting `metrics.enabled: false` disables the listener, Service, ServiceMonitor, PrometheusRule and metrics ingress. `metrics.service.enabled: false` keeps the listener available and omits the Service and ServiceMonitor.

`metrics.containerPort` and `healthProbes.containerPort` control the listener ports by default. If you override either `bindAddress` explicitly, keep its port in sync with the corresponding container port. The startup and liveness probes use `/healthz` and the readiness probe uses `/readyz` on port `8081` by default.

Enable `metrics.serviceMonitor.enabled` and `metrics.prometheusRule.enabled` only when their monitoring CRDs are installed. `grafana.dashboard.enabled` creates a dashboard ConfigMap for a provisioner. See [Observability](@/observability.md) for dashboard and logging details.

### Webhook

The optional ownership webhook is disabled by default. With `webhook.enabled: true`, the API server contacts the webhook Service over HTTPS on port 443, forwarded to `webhook.port` (default `9443`). Scope admission with `webhook.namespaceSelector` when needed.

- The default certificate configuration needs cert-manager and its CA injector. Supply `webhook.certManager.issuerRef` to use an existing issuer. Otherwise the chart creates a namespaced self-signed Issuer. Certificate lifetime defaults to `2160h` and renewal starts `720h` before expiration.
- For externally managed certificates, set `webhook.certManager.enabled: false`, provide `webhook.caBundle` as base64 and create the TLS Secret `snowplane-webhook-cert` for the default release. Cover the Service DNS name `snowplane-webhook.snowplane-system.svc`. Adjust both names for other releases.
- `webhook.failurePolicy: Ignore` permits requests when the webhook is unavailable. Use `Fail` only after testing connectivity, certificate renewal and recovery. An explicit admission rejection blocks the request with either setting.

## RBAC

The chart binds the controller ClusterRole to its service account. It includes cluster-wide reads of Secrets, ConfigMaps and Namespaces by default. The controller also has a namespaced Role for leader election and protected ownership Leases. Limiting `watchNamespaces` narrows cache scope while the cluster-wide permissions remain in effect.

Set `rbac.secrets.read: false` for [workload identity](@/workload-identity.md) deployments that require no Secret references. This removes the chart's Secret read grant, disables Secret watches and bypasses the Secret cache. Direct API reads still require permission. For a projected OIDC token, set `workloadIdentity.enabled: true` and `workloadIdentity.audience` to the audience trusted by Snowflake. The default file is `/var/run/secrets/snowflake/token`.

FieldExport write grants are off by default. Prefer namespaced permissions as described in [Security Hardening](@/production-guide.md#security-hardening). The optional `rbac.secrets.write` and `rbac.configMaps.write` apply cluster-wide. Secret writes require Secret reads.

Bind the `snowplane-viewer` or `snowplane-editor` ClusterRole explicitly in the intended namespace. Neither aggregates into Kubernetes built-in roles. The editor can mutate most Snowflake resources, including grants. It has read access only to ProviderConfig, FieldExport and SQLStatement. Use narrower custom roles for untrusted users.

## Check the exact release

Use the chart version, controller digest and CRD bundle from the same release. Inspect `support.json` for its revision and the tested operations. Compare the installed schemas and deployment image before granting the service identity access to Snowflake.

```sh
helm list -n snowplane-system
kubectl -n snowplane-system get deployment snowplane -o jsonpath='{.spec.template.spec.containers[*].image}'
kubectl get crd databases.snowplane.hupe1980.github.io -o jsonpath='{.spec.versions[*].name}'
```

A served API version alone does not establish schema equality. Compare the installed specs with the reviewed bundle and use the [evidence table](@/production-guide.md#what-has-been-verified).

## Upgrade

[Helm installs missing CRDs on first install](https://helm.sh/docs/chart_best_practices/custom_resource_definitions/) and skips existing ones. Review the [upgrade procedure](@/upgrade.md), back up resources and compare the schemas before applying them. With a reviewed values file that pins the matching image, run each step in order.

```bash
kubectl diff --server-side -f charts/snowplane/crds/
kubectl apply --server-side -f charts/snowplane/crds/
helm upgrade snowplane charts/snowplane -n snowplane-system -f values.yaml --wait
```

`kubectl diff` returns exit status 1 when changes exist. Investigate ownership conflicts before applying. Reversing a Helm release leaves separately applied CRD changes in place. Keep the controller and credentials available while deleting managed resources so finalizers can run.
