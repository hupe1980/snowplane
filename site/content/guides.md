+++
title = "Documentation"
description = "Learn how Snowplane connects Kubernetes manifests to Snowflake objects. Choose an installation, authentication method and management policy."
weight = 10
aliases = ["docs"]
[extra]
group = "Get started"
+++

Snowplane is a Kubernetes operator for Snowflake. A manifest describes the object you want. The controller checks Snowflake, makes permitted changes and reports what it observed through the Kubernetes API.

## Start here

1. [Install the operator](@/getting-started.md) and observe an existing database without taking ownership.
2. [Choose a Snowflake role](@/snowflake-role-setup.md) and [authentication method](@/workload-identity.md).
3. [Set management policies](@/annotations.md) for adoption, drift correction and deletion.
4. [Explore the API](@/api-reference.md) to find spec fields and status values for each resource.

## How does a manifest become a Snowflake object?

A Database references a ProviderConfig. A Schema can reference that Database, and a Table can reference both parents. Each controller waits for a current, ready parent before using its Snowflake name. See [dependencies](@/resource-dependencies.md) and the [reconciliation lifecycle](@/architecture.md).

## Can I use existing Snowflake objects?

Yes. Start with `spec.managementPolicies.observeOnly: true`. Confirm the account and target before adopting an existing object.

[Review Terraform state offline](@/tfimport.md), inspect a [dbt project](@/dbt-projects.md), [check a release plan](@/dbt-release.md) or check a [Streamlit version](@/streamlit.md). Use a [delivery check](@/delivery-checks.md) to gate downstream validation.

## What should I check before production?

Review [access boundaries](@/enterprise-multi-tenancy.md), [Helm settings](@/helm-chart.md) and the [production checklist](@/production-guide.md). Set up [monitoring](@/observability.md) and practice [recovery](@/troubleshooting.md) in a sandbox. Keep only one writer per Snowflake target.
