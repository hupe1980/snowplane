+++
title = "Drift detection"
description = "Choose between automatic correction, detect-only mode and observation for externally modified Snowflake objects."
weight = 100
[extra]
group = "Manage resources"
+++

Drift occurs when observed Snowflake properties differ from the desired fields in a managed resource. The operator compares observations periodically and after relevant events. It uses the last spec hash to distinguish a changed manifest from an external edit.

## Choose the response

| Policy | External change | Manifest change |
| --- | --- | --- |
| `correct` | Reconcile supported mutable differences | Apply the desired update |
| `detect-only` | Report drift without automatic correction | Apply the desired update |
| `observeOnly: true` | Read status without taking ownership | Continue observing |

```yaml
spec:
  managementPolicies:
    driftPolicy: detect-only
```

Detect-only still allows creation and deletion. For inventory, choose [observe-only](@/annotations.md) and an orphan deletion policy instead.

## What gets compared?

Each adapter defines the fields it can observe. Snowflake may normalize values or apply account defaults. A missing optional field normally leaves an unmanaged value alone. Removing a previously managed value can issue an UNSET if supported. Immutable differences require an explicit decision about replacement.

The default uses targeted changes. Only enable full definitions after reviewing how the resource handles omitted properties. Adoption can fill missing fields from Snowflake. Review the resulting spec before a GitOps tool reapplies the manifest.

## Read a field comparison

Database, Schema, Warehouse and Streamlit publish `status.comparison` from the same observation used to reconcile. The projection lists sorted field paths, never old or new values. The maximum is 32 fields. Other status fields can still contain sensitive metadata.

```sh
kubectl get warehouse/etl -n analytics -o json | jq '.status | {comparison, binding, conditions}'
```

| Outcome | Meaning | Next action |
| --- | --- | --- |
| `Match` | Compared fields agree for this generation. | Check Ready and Synced too. |
| `Change` | A mutable value differs. | Review listed paths and the intended policy. |
| `Conflict` | At least one immutable property differs. | Verify identity and plan replacement manually. |
| `Incomplete` | A requested value or safe removal cannot be proven. | Restore visibility or the previously managed field. |

| Resource | Observable fields used for comparison |
| --- | --- |
| Database | Exact name, transient setting, comment, retention, extension time, collation, invalid-character handling, storage serialization, logging and tracing levels, catalog and external volume |
| Schema | Database fields where applicable, plus exact parent name and managed access. Catalog and external volume are database settings. |
| Warehouse | Exact name and resource monitor, size, type, comment, auto-resume, auto-suspend, scaling policy, cluster bounds, concurrency, statement and queue timeouts, query acceleration and scale factor |
| [Streamlit](@/streamlit.md#change-managed-fields) | Exact name, database, schema, query warehouse, main filename, comment, title and managed external access integrations. Live files and viewer access require separate checks. |

Resource monitor names retain their case. For example, `Budget` and `BUDGET` can identify different monitors. Size labels such as `X-Small` normalize to `XSMALL`. A requested `false` or zero participates in comparison. Warehouse `generation` and `resourceConstraint` lack a reliable readback. An explicit setting can therefore prevent verification. Do not infer account-wide compliance from a match.

These four kinds use targeted changes even when `createOrAlter` is requested. Adoption leaves omitted fields unmanaged. An unverifiable reset stays pending. Streamlit can verify the removal of previously managed integrations from explicit empty lists. After an acknowledged change, persistent differences trigger read-only verification. Five inconclusive readings or a five-minute deadline put the binding on hold. Check query history, account identity and the external object before [recovery](@/architecture.md#cleanup-and-recovery).

## Can I change a dynamic table query?

Yes. Check the existing query before adoption. Snowplane takes the manifest query as the baseline at adoption. [SHOW DYNAMIC TABLES](https://docs.snowflake.com/en/sql-reference/sql/show-dynamic-tables) returns the full creation command, so Snowplane tracks edits to `spec.query` through `status.queryHash`. It cannot detect a query edited directly in Snowflake from that hash.

Review the entire definition before setting `spec.managementPolicies.createOrAlter: true` and changing the query. Snowflake can [reinitialize the table](https://docs.snowflake.com/en/sql-reference/sql/create-dynamic-table) and reset omitted properties. If the account rejects the full definition, a targeted ALTER cannot apply the query change. Restore the previous query or resolve the Snowflake error before retrying.

## Investigate a difference

Compare the current generation, status conditions and actual Snowflake properties using the provider role. Check the [observation interval and metrics](@/observability.md). If a second tool keeps changing the same field, establish one writer before re-enabling automatic correction.
