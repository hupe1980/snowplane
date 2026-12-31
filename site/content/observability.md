+++
title = "Observability"
description = "Read controller metrics, resource conditions and Kubernetes events to diagnose slow or failed reconciliations."
weight = 190
[extra]
group = "Operate"
+++

Check the Ready and Synced conditions on individual resources. Use controller metrics to determine whether a delay affects one resource, a provider or the entire installation.

## Pod probes

The chart uses port `8081` by default. Startup and liveness call `/healthz` to check the process. Readiness calls `/readyz` to decide whether this replica can serve. A standby can become ready before winning leadership. A manager with no providers can also be ready. Health requests make zero Snowflake calls.

For a failed check, inspect `/readyz/local` on the affected pod. The aggregate response withholds the reason, including in verbose mode. The local check returns a fixed category.

| Category | What to check |
| --- | --- |
| `CacheStarting` | Initial informer synchronization is pending. Check Kubernetes connectivity, list/watch permissions and the watched namespaces. |
| `ListenerUnavailable` | The enabled admission listener failed its local serving check. Inspect the webhook port, mounted certificate and manager logs. |
| `Draining` | Shutdown was requested. Check the rollout and replacement replica. |

A successful startup check of the cache records initial synchronization only. Monitor subsequent informer errors separately. The local listener check cannot confirm whether the API server trusts the certificate or can reach the webhook Service.

## Provider outages

Alert on `snowplane_providerconfig_healthy == 0` for the affected provider. Inspect its current `Ready` condition, reason and observed generation. A missing time series can indicate a new provider, deleted provider or missing scrape. Check scrape coverage and reconcile activity before treating an absent series as healthy.

A failed provider leaves the replica available for other tenants. The ProviderConfig controller verifies connectivity on its own schedule and when provider or watched credential changes trigger a refresh. Its checks are independent of pod probes. To see the verification rate across replicas, query

```text
sum by (result) (
  rate(snowplane_snowflake_operation_total{controller="providerconfig",operation="ping"}[10m])
)
```

## Metrics

Scrape the controller's `/metrics` endpoint. See the [Helm settings](@/helm-chart.md#metrics-and-health) for the Service, ServiceMonitor and alert rules.

| Metric | Question it helps answer |
| --- | --- |
| `snowplane_reconcile_total` | Which controllers are reconciling and with what result? |
| `snowplane_reconcile_duration_seconds` | How long does a full reconciliation take? |
| `snowplane_snowflake_operation_duration_seconds` | Which Snowflake operations are slow? |
| `snowplane_drift_detected_total` | How often is drift being reported? |
| `snowplane_orphaned_resources_total` | How often was external cleanup explicitly abandoned? |

To compare the 95th percentile of reconciliation times over the last ten minutes across controllers, use this PromQL query.

```text
histogram_quantile(0.95,
  sum by (le, controller) (
    rate(snowplane_reconcile_duration_seconds_bucket[10m])
  )
)
```

Look at request volume alongside latency. A lack of observations may indicate disabled controllers or incorrect namespace filters. Confirm [capacity assumptions](@/capacity-planning.md) before increasing concurrency.

## Conditions and events

Inspect the resource in its own namespace. A Ready condition should report the current generation. An observation can succeed even when a desired change remains blocked. Compare Ready, Synced, drift information and the binding phase.

```sh
kubectl describe database/my-database -n snowplane-system
kubectl get events -n snowplane-system --sort-by=.metadata.creationTimestamp
kubectl logs -n snowplane-system deployment/snowplane --since=15m
```

For `DeleteBlocked`, restore the provider and privileges before retrying. For `OperationUncertain`, check query history before attempting manual recovery. See [troubleshooting](@/troubleshooting.md).

## Traces and logs

Correlate the provider, controller kind, namespace, resource and operation timestamp. Treat logs and traces as sensitive operational data. Restrict access and retention. Avoid adding SQL text, credentials, raw result data or per-resource identifiers to metric labels.
