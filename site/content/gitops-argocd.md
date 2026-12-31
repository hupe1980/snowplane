+++
title = "Argo CD"
description = "Deploy Snowplane resources with Argo CD. Configure health checks, sync waves and resource ordering."
weight = 130
[extra]
group = "Integrate"
+++

Apply the provider before managed resources. Define sync waves for dependencies and check the current generation before treating a resource as healthy. Keep credentials outside Git.

## Health checks

Merge this group-specific health check into the existing `argocd-cm`. Use the actual kind in the configuration key. Repeat for other kinds that participate in the rollout. See [Argo CD custom health checks](https://argo-cd.readthedocs.io/en/stable/operator-manual/health/).

```yaml
data:
  resource.customizations.health.snowplane.hupe1980.github.io_Database: |
    local health = { status = "Progressing", message = "Waiting for reconciliation" }
    for _, c in ipairs((obj.status or {}).conditions or {}) do
      if c.type == "Ready" and c.observedGeneration == obj.metadata.generation then
        health.message = c.message or c.reason
        if c.status == "True" then
          health.status = "Healthy"
        elseif c.reason == "TerminalError" or c.reason == "ConflictDetected" then
          health.status = "Degraded"
        end
        break
      end
    end
    return health
```

## Sync waves

Place the ProviderConfig in wave zero. Give the Database wave one, the Schema wave two and its Tables wave three. Add the annotation to the relevant example under `metadata`.

```yaml
metadata:
  annotations:
    argocd.argoproj.io/sync-wave: "1"
```

Check each wave's health and event stream. A missing provider or parent keeps dependents waiting. See [dependencies](@/resource-dependencies.md).

## Review differences and pruning

Keep the desired manifest focused on spec and user-owned metadata. On adoption, review any fields filled from Snowflake. Avoid blanket ignore rules that hide policy or credential changes.

Removing a manifest with pruning enabled can drop its Snowflake target with an explicit `Delete` policy. To retain an object, first commit `spec.deletionPolicy: Orphan` and verify it on the live resource. Remove the manifest in a subsequent sync.

## Validate a revision

After Argo CD reports health, run the [read-only review](@/delivery-checks.md) from a trusted pipeline. For a standalone Database, give the reviewer get access to that Database and its provider. Bind the check to the approved UID, generation, account and provider revision. A failed check blocks promotion independently of reconciliation.
