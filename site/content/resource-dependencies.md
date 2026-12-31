+++
title = "Dependencies and exports"
description = "Resolve parent references and publish status fields to a ConfigMap or Secret with FieldExport."
weight = 90
[extra]
group = "Manage resources"
+++

Use Kubernetes references when another Snowplane resource owns a parent. Use an exact Snowflake name when the parent is managed elsewhere. Avoid providing both forms.

## Refer to a parent

```yaml
apiVersion: snowplane.hupe1980.github.io/v1alpha1
kind: Schema
metadata:
  name: my-schema
  namespace: snowplane-system
spec:
  name: MY_SCHEMA
  databaseRef:
    name: my-database
  providerRef:
    name: default
```

`databaseRef.name` identifies the Kubernetes Database. Its resolved Snowflake name can differ. The database must be ready for the current generation and have no pending deletion. The operator watches parent changes and queues affected children. With a raw `databaseName` it can instead check existence before issuing SQL.

## Cross-namespace references

Omitting `namespace` resolves a reference locally. For shared infrastructure set the parent's namespace explicitly. The operator must watch both namespaces and have permission to read the parent.

Both provider use and object references default to the same namespace. Shared Schema access requires [explicit delegation](@/enterprise-multi-tenancy.md). A named reference must match the verified account and region, provider revision and current parent. Secret reads stay local even when a remote object reference is authorized.

## Export a status value

FieldExport reads a ready resource and synchronizes a single ConfigMap or Secret key in the same namespace. First grant [scoped write access](@/production-guide.md#fieldexport).

```yaml
apiVersion: snowplane.hupe1980.github.io/v1alpha1
kind: FieldExport
metadata:
  name: database-name
  namespace: snowplane-system
spec:
  from:
    resource:
      kind: Database
      name: my-database
    path: .status.fullyQualifiedName
  to:
    kind: ConfigMap
    name: snowplane-exports
    key: database-name
```

Use a dedicated destination. For an existing target, explicitly set `app.kubernetes.io/managed-by=snowplane-fieldexport` and select a new key. The export's UID claims that key. The controller refuses conflicting keys and preserves other values during cleanup. Sensitive paths and their parent objects require Secret destinations. Secret exports omit the value hash from status.

## Check a dependency before delivery

A name alone can refer to a replacement object. For an external release job, verify the UID, generation, provider and operation evidence together. The [delivery check](@/delivery-checks.md) shows how to reject stale input.

## Delete in dependency order

Remove exports and children before parents. For example, delete tables before schemas, schemas before databases and providers last. Wait for each finalizer to finish. A missing parent can prevent the controller from resolving the original target. See [troubleshooting](@/troubleshooting.md).
