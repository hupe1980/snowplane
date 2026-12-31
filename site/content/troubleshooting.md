+++
title = "Troubleshooting"
description = "Diagnose unready resources, failed adoption, pending deletion, uncertain SQL operations and FieldExport conflicts."
weight = 210
[extra]
group = "Operate"
+++

Start with the object's conditions and events. Check the provider before changing a manifest. A ready Deployment alone cannot establish that the account is reachable.

```sh
kubectl describe database/my-database -n snowplane-system
kubectl describe providerconfig/default -n snowplane-system
kubectl get events -n snowplane-system --sort-by=.metadata.creationTimestamp
```

## Why is my resource unready?

| Reason or symptom | What to check |
| --- | --- |
| `ResourceExists` | Verify the existing owner and choose observation or explicit adoption. |
| `DependencyNotReady` | Check parent names, namespace permissions, deletion timestamps and the Ready condition's observed generation. |
| `RoleNotAllowed` | Verify both the provider role and the requested `useRole` against the allowlist. |
| `DatabaseNotAllowed` or `SchemaNotAllowed` | Compare exact identifier case, the parent database and the provider's allowed names. |
| `ReconcilePaused` | Set `spec.paused: false` to resume remote work. |
| `ConflictDetected` | Check for another owner or a changed account, region or identifier. Restore the original target before cleanup. |
| `VisibilityLost` | A previously bound target is missing or ambiguous. Review privileges and identity. Retain the old claim with `Orphan` and use a new reviewed resource to adopt the verified target. |
| `VerificationPending` | Inspect `status.comparison` for missing or stale fields. A pending acknowledged write gets up to five reads within five minutes. |
| `OperationUncertain` | An attempted change or reversal may have succeeded. Check Snowflake query history before acting. Follow [SQL recovery](@/sql-statement.md#recover-an-uncertain-operation). |
| No events | Verify the namespace is watched and the controller and shard are running. SQLStatement is disabled by default. |

## Did a credential change interrupt a write?

When `DependencyNotReady` reports that no SQL was sent, check the provider Secret for rotation or a deletion timestamp. Wait for the provider to verify its current credentials. Compare `status.credentialVersion` on the provider against `status.source.credentialVersion` on the object and check that its parents have also refreshed. A disabled Secret watch can delay verification until the next provider check. If `OperationUncertain` appears, inspect query history and compare the actual definition before attempting recovery. A failed [full-definition table change](https://docs.snowflake.com/en/sql-reference/sql/create-or-alter) may have applied only some changes.

## Why is deletion stuck?

`DeleteBlocked` keeps ownership pending when cleanup cannot be confirmed. Restore the original provider, credentials, parent access and Snowflake privileges. Check dependencies before removing a database or schema. A message that an object does not exist or is unauthorized can also indicate missing privileges.

If you deliberately want to leave the object in Snowflake, record who will own it, then use the following escape hatch. This can leave billable resources.

```sh
kubectl annotate database/my-database -n snowplane-system \
  snowplane.hupe1980.github.io/abandon-on-delete=true --overwrite
```

## How do I retry after fixing access?

Change the [reconciliation trigger](@/annotations.md#request-a-reconciliation). Changing arbitrary labels or annotations has no effect. If a create remains in phase `Created`, check visibility using the same account and role. Acknowledged creates wait for confirmation. They are not submitted repeatedly.

## Why is an export failing?

Verify that the source is ready for its current generation. Check [destination ownership](@/production-guide.md#fieldexport), namespace permissions and protected fields. Avoid replacing a claimed key or stripping its annotations. Leave write access in place until the export finalizer completes.

## Collect evidence

Record the controller revision, affected kind, observed generation, conditions and relevant event times. Remove identifiers, SQL and credential values before sharing diagnostics. See [metrics and logs](@/observability.md).
