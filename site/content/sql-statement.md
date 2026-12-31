+++
title = "SQLStatement"
description = "Run one SQL statement with explicit retry and reversal policies. Recover safely when an execution outcome is uncertain."
weight = 110
[extra]
group = "Manage resources"
+++

Use SQLStatement only for operations missing from the typed API. Anyone allowed to supply SQL can exercise the privileges of the selected Snowflake role. Restrict create, update and delete permissions and keep credentials out of SQL text.

## Enable the controller

The default is disabled. Set `controller.enableSQLStatement: true` in Helm or pass `--enable-sql-statement`. Review the [namespace policy and role requirements](@/production-guide.md#sqlstatement-security) first.

## Submit one statement

Provide one statement per field. Snowplane passes it intact to the driver and requires a statement count of one. Use separate resources for independent operations. A semicolon inside quoted text stays inside the statement.

```yaml
apiVersion: snowplane.hupe1980.github.io/v1alpha1
kind: SQLStatement
metadata:
  name: grant-events
  namespace: snowplane-system
spec:
  providerRef:
    name: default
  deletionPolicy: Delete
  execute: GRANT SELECT ON TABLE MY_DATABASE.MY_SCHEMA.EVENTS TO ROLE MY_ROLE
  observe: SHOW GRANTS ON TABLE MY_DATABASE.MY_SCHEMA.EVENTS
  observeExpect:
    - column: privilege
      value: SELECT
    - column: grantee_name
      value: MY_ROLE
  revert: REVOKE SELECT ON TABLE MY_DATABASE.MY_SCHEMA.EVENTS FROM ROLE MY_ROLE
```

This example assumes the role and table exist. A pre-existing matching grant requires adoption. The typed grant resources in the [API reference](@/api-reference.md) are preferable for regular permission management.

## Execution and verification

- `execute` and `revert` are immutable. To change either, plan a replacement and decide what to do with the old effect first.
- `observe` must start with `SELECT`, `SHOW`, `DESC` or `DESCRIBE`. At least one row must satisfy all expectations. Column names and values use case-insensitive matching. Return only the columns and rows you need.
- Without `observe`, the controller uses the acknowledged execute hash. It cannot detect subsequent drift.
- The operator never automatically replays an uncertain execution. Each reconciliation uses an isolated connection and discards it afterwards.
- A managed reversal requires explicit `deletionPolicy: Delete`. The default `Orphan` retains the effect. The controller never automatically repeats an interrupted reversal.
- `DROP`, `TRUNCATE`, `DELETE` and `REMOVE` in either write field require `dangerousAllowDestructive: true`. The optional denylist checks all three fields. Keyword checks cannot enforce a privilege boundary. Use Snowflake grants and restrict Kubernetes access.

## Recover an uncertain operation

If `status.binding.phase` remains `Executing` or `Reverting` after interruption, the operator cannot tell whether Snowflake committed the operation. `OperationUncertain` stops automatic replay.

1. Inspect `kubectl describe sqlstatement/grant-events -n snowplane-system` and query history for the provider user, role and time window.
2. Check the actual effect. For a grant, inspect grants on the table. Do not retry until you can distinguish completion from failure.
3. If you choose manual recovery, set `snowplane.hupe1980.github.io/abandon-on-delete=true` and delete the manifest to release it without further SQL. Reconcile any remaining external effects manually.
4. Create a replacement only after establishing the desired outcome. Verify the resulting grant and effective role privileges.
