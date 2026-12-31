+++
title = "API lifecycle"
description = "Inspect installed Snowplane API versions and plan safe controller and CRD changes."
weight = 250
[extra]
group = "Develop"
+++

Snowplane serves `snowplane.hupe1980.github.io/v1alpha1`. The operator is pre-release. Resource names, validation rules, defaults and status fields may change before a stable release.

## Inspect the installed API

```sh
kubectl api-resources --api-group=snowplane.hupe1980.github.io
kubectl explain database.spec
kubectl get crd databases.snowplane.hupe1980.github.io \
  -o jsonpath='{.status.storedVersions}'
```

Use the [generated API reference](@/api-reference.md) for the current source revision. Compare the installed schemas before applying new manifests.

## Disable a controller

A CRD can remain available while its controller is disabled. The API server can accept a resource without any controller to reconcile it. Resolve pending deletions before changing `controller.enableAlphaResources`, `controller.disableControllers` or the SQLStatement gate. Re-enable the matching controller if finalizers are waiting for it.

## Remove a resource type

Inventory all namespaces first. Choose retention or cleanup for each target, remove dependents and verify finalizers are gone. Deleting a CRD deletes its Kubernetes instances. Follow the [upgrade procedure](@/upgrade.md) before changing schemas or controller versions.
