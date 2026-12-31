+++
title = "Flux"
description = "Manage Snowflake resources with Flux Kustomizations. Set dependencies, readiness checks and reconciliation order."
weight = 140
[extra]
group = "Integrate"
+++

Split providers, databases and children into [Flux Kustomizations](https://fluxcd.io/flux/components/kustomize/kustomizations/). Make each layer wait for the parents it consumes. The example assumes a GitRepository called `snowflake-infra`, a ready provider and a database manifest named `my-database` in the indicated path.

## Order the deployment

```yaml
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: snowflake-databases
  namespace: flux-system
spec:
  interval: 5m
  sourceRef:
    kind: GitRepository
    name: snowflake-infra
  path: ./databases
  prune: false
  healthChecks:
    - apiVersion: snowplane.hupe1980.github.io/v1alpha1
      kind: Database
      name: my-database
      namespace: snowplane-system
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: snowflake-schemas
  namespace: flux-system
spec:
  interval: 5m
  sourceRef:
    kind: GitRepository
    name: snowflake-infra
  path: ./schemas
  dependsOn:
    - name: snowflake-databases
  prune: false
  wait: true
```

Flux checks the Database before the schemas layer can proceed. Snowplane independently verifies the current Ready condition when resolving a reference. Inspect both layers when a deployment stalls.

## Prune deliberately

This example leaves pruning disabled. Removing YAML from Git leaves the corresponding resource in Kubernetes. If you enable pruning, deleting a managed resource can drop the remote object with an explicit `Delete` policy. Apply and verify `spec.deletionPolicy: Orphan` first when you need to keep it. Remove children before providers.

## Share an observed value

Use a dedicated [FieldExport](@/resource-dependencies.md#export-a-status-value) target for non-sensitive values required by downstream workloads. Restrict who can create exports and who can read their destinations.

## Validate a revision

After Flux reports health, run the [read-only review](@/delivery-checks.md) from a trusted pipeline. For a delegated Schema, bind the trusted reviewer to the two named read-only Roles in the platform and feature namespaces. Bind the check to the approved UID, generation, account and provider revision. A failed check blocks promotion independently of reconciliation.
