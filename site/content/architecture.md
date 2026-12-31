+++
title = "Architecture"
description = "Follow a reconciliation from event routing through provider authorization, ownership checks, writes and recovery."
weight = 240
aliases = ["concepts"]
[extra]
group = "Develop"
+++

A namespaced custom resource declares the desired state. The generic controller owns scheduling, policy, status and finalizers. A typed adapter resolves names, observes Snowflake, computes differences and builds the SQL for its resource. ProviderConfig handles connections. FieldExport copies selected status values to a local target.

## From event to query

1. A spec change, supported annotation change or the start of deletion enqueues the resource. Status-only updates do not wake the same controller. Ready changes on dependencies enqueue their children through namespace-qualified indexes.
2. Each shard checks the **child request key** after mapping. It can therefore process changes from a parent owned by a different shard. All shards need visibility of the dependencies they watch.
3. Local retention decisions run first. Paused resources otherwise issue no Snowflake operations. The controller authorizes the provider, resolves current references and checks database, schema and role restrictions.
4. The adapter constructs an identifier. A different account, region or identifier from the recorded binding blocks updates and drops. For overloaded functions and procedures the identifier includes the argument signature.
5. The controller adds a finalizer before creating or adopting. The watch resumes work once the cache sees the finalizer. The controller observes the object, acts on the result, verifies writes and records status. Normal reconciliations schedule another observation to detect drift.

Provider clients are cached. Each connection disables secondary roles, enforces case-sensitive quoted identifiers and checks account, region, role and user. If a [role-restricted token](https://docs.snowflake.com/en/user-guide/programmatic-access-tokens) prevents role changes, Snowplane verifies that no secondary roles are requested or active. Replacement connections must match the pool identity. SQLStatement uses a separate pinned connection that is discarded after the reconcile. Credential rotation invalidates cached clients. Role overrides use a connection scoped to the operation. A failed role reset discards the connection. Rate limiting and a provider circuit breaker bound repeated attempts. Turning off Secret watches requires a separate plan for credential refresh.

## Who owns the object?

The controller reserves a target with an atomic Lease creation in its protected namespace. The key covers the measured account, region, object family and identifier. The holder is the Kubernetes UID. Reservations never expire into automatic takeover. Restrict create, update and delete on these Leases. Managers sharing the same coordination namespace arbitrate through Kubernetes even if their watches cover different namespaces. A conflicting request receives `ConflictDetected` before SQL dispatch. The optional webhook rejects obvious duplicates early. The controller resolves the provider before deciding whether identical names share a target. Neither a label nor a finalizer grants authority to drop an object.

| Persisted state | Controller action |
| --- | --- |
| No binding, existing object | Return `ResourceExists` unless explicitly adopting. Observe-only reads do not adopt. |
| No binding, object missing | Create exclusively unless adopting. An adoption request waits for the existing target. |
| `Executing` | An attempt was recorded. A lost acknowledgement blocks automatic replay. |
| `Created` | Creation was acknowledged. Wait for successful observation without sending another create. |
| `Verifying` | A targeted update was acknowledged. Recheck fields without repeating the write. |
| `Held` | Evidence is missing, ambiguous or stale. Review the target and use explicit retention to relinquish management. |
| `Retained` | Local write authority was withdrawn before releasing the reservation. |
| `Managed` | Reconcile the confirmed target. Apply desired changes and the selected drift policy. |
| `Reverting` | Cleanup SQL may have run. Stop automatic reversal if finalization was interrupted. |

A successful managed deletion or explicit retention removes only Snowplane's finalizer. Metadata patches and status writes include the Kubernetes resource version. A concurrent change forces the controller to read again. Restrict permission to write the status subresource.

These records cannot make Kubernetes and Snowflake one transaction. After a lost acknowledgement, inspect Snowflake history, explicitly retain the target and use a new resource for reviewed adoption. A Lease coordinates only controllers using the same Kubernetes namespace for reservations. Check ownership before approving it. Another cluster, an external SQL client or a replacement under the same name can invalidate assumptions. Coordinate one writer per target.

## Which operations are allowed?

| Kind | Write boundary |
| --- | --- |
| Database, Schema, SecondaryDatabase, SharedDatabase | Acquisition and supported edits only. Removal retains the parent. |
| Grants, assignments, policy attachments, masking applications, tag associations and table constraints | Confirm the relationship and its scope before any supported reversal. |
| DBTProject | Inspect the existing project. No execution or deployment. |
| SQLStatement | Explicit administrative opt-in with a separate acknowledgement and reversal policy. |
| Other registered managed objects | Exclusive creation or explicit adoption. Require a current observation before remote cleanup. |

ProviderConfig and FieldExport have separate controllers. A new managed kind must be classified before the controller accepts it. The [API reference](@/api-reference.md) lists the fields for each kind.

## Credential changes

Each verified provider publishes `status.credentialVersion`. Before using a Secret, a dependent checks the current revision against that verified value. A stale dependency remains unavailable until its controller records fresh evidence. Recreating a provider or its Secret starts a new connection pool, even when the name and settings are identical. A metadata-only Secret edit refreshes the evidence without forcing a reconnect.

## Updates and drift

Before an update or remote cleanup, Snowplane records the attempt, checks the Lease and revalidates the resource, parents and provider. For Secret authentication it compares the Secret UID and resource version using a [metadata-only read](https://kubernetes.io/docs/reference/using-api/api-concepts/#metadata-only-fetches). A changed or terminating Secret stops dispatch. When no statement was sent, a successful status update restores the previous binding. If that update fails, the attempt stays blocked for review.

The default path calculates targeted changes. Some resources use replacement-style SQL for particular definitions. On supported kinds, opting into `createOrAlter` supplies a full definition. [Snowflake documents](https://docs.snowflake.com/en/sql-reference/sql/create-or-alter) that omitted properties may be reset. Review defaults before enabling it. A failed `CREATE OR ALTER TABLE` can leave partial changes. Snowplane stops for review without trying a second statement.

Database, Schema, Warehouse and Streamlit preserve omitted fields on adoption and use [targeted comparison](@/drift-detection.md). Other adapters can fill omitted properties from observed state. Review the resulting spec before committing it to Git. Failed verification after an alteration keeps the resource unready until observation succeeds.

## Cleanup and recovery

- Observe-only, orphan, abandon and unconfirmed claims release locally, even when paused or disconnected. A paused, managed deletion waits for reconciliation to resume.
- Managed cleanup requires access to the matching target. A failed read leaves deletion pending. A missing or ambiguous object enters `Held` even if the same name later reappears. A missing provider, missing parent or an ambiguous authorization error can leave the finalizer pending. Delete children before parents. Restore access or explicitly retain the target.
- For `OperationUncertain`, inspect query history and the actual object before acting. See [SQL recovery](@/sql-statement.md).
- FieldExport claims one key by UID. Cleanup preserves unrelated values and pre-existing targets. Only an empty object created by the exporter is eligible for removal.

See [policies](@/annotations.md), [troubleshooting](@/troubleshooting.md), [resource dependencies](@/resource-dependencies.md) and [capacity planning](@/capacity-planning.md).
