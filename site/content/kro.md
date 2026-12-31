+++
title = "kro compositions"
description = "Compose Snowflake resources as application-specific Kubernetes APIs using kro ResourceGraphDefinitions."
weight = 150
[extra]
group = "Integrate"
+++

A kro ResourceGraphDefinition lets platform teams define a single Kubernetes API for a set of related Snowplane resources. The kro controller manages the Kubernetes graph. Snowplane reconciles the individual objects with Snowflake.

## Choose a graph

| Kind | Resources |
| --- | --- |
| [SnowflakeProject](https://github.com/hupe1980/snowplane/blob/main/kro/snowflake-project.yaml) | Database, schema, warehouse, role and grants |
| [TaggedTable](https://github.com/hupe1980/snowplane/blob/main/kro/tagged-table.yaml) | Table and tag associations |
| [SnowflakePipeline](https://github.com/hupe1980/snowplane/blob/main/kro/data-pipeline.yaml) | Table, stream and task |
| [SnowflakeRBAC](https://github.com/hupe1980/snowplane/blob/main/kro/rbac-stack.yaml) | Role, grants and assignment |

## Install and review

Install [kro](https://kro.run/) and Snowplane in a sandbox. Configure a ready provider, then review the selected graph's defaults and privileges. Run the following from the repository root.

```sh
kubectl apply --dry-run=server -f kro/snowflake-project.yaml
kubectl apply -f kro/snowflake-project.yaml
kubectl get resourcegraphdefinitions
```

Wait for the definition to become active. Check the [example instance](https://github.com/hupe1980/snowplane/tree/main/kro) against your installed schema before applying it. A graph can create billable resources and grant account access.

## Diagnose an incomplete graph

Inspect the first unready child and its dependencies. Check its provider, Snowflake role, ownership and current generation. The default `Orphan` policy retains Snowflake objects and grants. Check each child for an explicit [cleanup policy](@/annotations.md#pause-and-delete) before removing the instance.
