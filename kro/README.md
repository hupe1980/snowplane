# kro ResourceGraphDefinitions

These [kro](https://kro.run) examples compose Snowplane resources into project-level APIs. Review the generated resources, target namespace and deletion policies before deploying a graph. A graph may create billable resources or grant access.

## Prerequisites

Install kro with collection support, the Snowplane CRDs and the controller. Create a ready ProviderConfig called `default` in the namespace that owns the graph instance.

## Compositions

| RGD | Custom Kind | Resources Created | Key Feature |
|:----|:------------|:------------------|:------------|
| [snowflake-project.yaml](snowflake-project.yaml) | `SnowflakeProject` | Database, Schema, Warehouse, AccountRole, GrantPrivilegesToAccountRole | Project bootstrap |
| [tagged-table.yaml](tagged-table.yaml) | `TaggedTable` | Table, N × TagAssociation | `forEach` collections |
| [data-pipeline.yaml](data-pipeline.yaml) | `SnowflakePipeline` | Table, StreamOnTable, Task | Conditional resources |
| [rbac-stack.yaml](rbac-stack.yaml) | `SnowflakeRBAC` | AccountRole, N × GrantPrivilegesToAccountRole, AccountRoleAssignment | `forEach` grants |

## Create a project

```bash
# Install one definition and wait for Active status
kubectl apply -f kro/snowflake-project.yaml

# Verify the definition
kubectl get resourcegraphdefinitions -o wide

# Create a sandbox instance
cat <<EOF | kubectl apply -f -
apiVersion: kro.run/v1alpha1
kind: SnowflakeProject
metadata:
  name: analytics
  namespace: data-team
spec:
  name: analytics
  environment: dev
  warehouseSize: XSMALL
  providerRef:
    name: default
EOF

# Check each child resource
kubectl get databases,schemas,warehouses,accountroles,grantprivilegestoaccountroles -n data-team
```

The examples retain Snowflake objects and grants by default. Review child deletion policies and wait for finalizers before removing the provider.

See [kro compositions](../site/content/kro.md) for deployment and recovery guidance.
