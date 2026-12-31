+++
title = "Management policies"
description = "Choose when Snowplane observes, adopts, updates and deletes a Snowflake object. Learn how to pause and trigger reconciliation."
weight = 80
[extra]
group = "Manage resources"
+++

Set policies under `spec.managementPolicies` on a managed Snowflake resource. Use `kubectl explain database.spec.managementPolicies` to see the schema installed in your cluster.

| Field | Default | When to change it |
| --- | --- | --- |
| `observeOnly` | `false` | Set to `true` to read a resource without creating, altering or dropping it. Observation gives up management. |
| `adoptionPolicy` | `fail-if-exists` | Use `adopt` to manage an existing object after checking its owner. |
| `driftPolicy` | `correct` | Use `detect-only` to report external changes while allowing updates driven by your manifest. |
| `createOrAlter` | `false` | Enable only for a complete definition on supported resources. Omitted properties can reset. |

Start an inventory with the following fields. If the object is missing, the controller reports it and leaves it missing.

```yaml
spec:
  deletionPolicy: Orphan
  managementPolicies:
    observeOnly: true
```

To start managing that target, disable observation and explicitly select `adopt`. If the target cannot be seen, adoption stops. Review any fields filled by the adapter before updating Git. Setting `driftPolicy: detect-only` alone still permits creation and deletion.

## Pause and delete

`spec.paused: true` suspends remote work, including pending drops. Resume with `false`. Local retention can finish while paused.

`spec.deletionPolicy` defaults to `Orphan`. This releases management on deletion and leaves the object, its costs and any privileges in place. Choose `Delete` explicitly on supported resources to request a drop, revoke or reversal. Retain the provider and credentials until it finishes.

**Parent objects are retained.** Database, Schema, SecondaryDatabase and SharedDatabase reject `Delete`. The operator has no parent-drop path. Snowflake defaults [DROP DATABASE](https://docs.snowflake.com/en/sql-reference/sql/drop-database) and [DROP SCHEMA](https://docs.snowflake.com/en/sql-reference/sql/drop-schema) to `CASCADE`. An administrator or external tool can still remove retained children. Inventory dependencies, shares, grants and data before any manual cleanup.

## Request a reconciliation

Change the value of the supported trigger annotation to enqueue a fresh check. This respects pauses, policy checks and incomplete SQL operations. Unrelated annotations and label changes do not trigger reconciliation.

```sh
kubectl annotate database/my-database -n snowplane-system \
  snowplane.hupe1980.github.io/reconcile-trigger="$(date +%s)" --overwrite
```

## Optional annotations

The following annotations use the prefix `snowplane.hupe1980.github.io/`. Boolean values must be the exact string `"true"` to enable the option.

| Annotation | Effect |
| --- | --- |
| `abandon-on-delete` | Releases the finalizer without further remote cleanup. Check for retained resources and charges. |
| `allow-dangerous-grant` | Acknowledges restricted grants. Check Snowflake privileges before using it. |
| `force-new` | Skips selected adapter checks. It cannot replace a resource, change its bound target or override API validation. Plan immutable changes as an explicit replacement. |

## Controller metadata

The controller uses `status.binding` to check external identity. The `external-name-hash` label helps operators find similar names. Changing it cannot claim or release an object. The internal `late-initialized` annotation records when an adapter filled fields from Snowflake. Leave these values under controller control. See [architecture](@/architecture.md) for recovery behavior.
