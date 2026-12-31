+++
title = "Add a resource"
description = "Implement a Snowflake adapter, register its Kubernetes API and verify the controller lifecycle."
weight = 270
[extra]
group = "Develop"
+++

Start from an existing controller with the same Snowflake scope. Database is account-scoped, Schema belongs to a database and Table belongs to a schema. Use the existing adapter and lifecycle unless the resource genuinely requires a different state machine.

## Define the API

1. Add the Go types and Kubernetes markers under `api/v1alpha1`. Embed CommonSpec and CommonStatus. Model omitted options separately from explicit zero and false values.
2. Define immutable identity fields and validate mutually exclusive inputs in CEL and Go. Keep credentials in Secret references. Classify sensitive output fields before exposing them through FieldExport.
3. Register the type and accessor metadata in `hack/gen-accessors/main.go`. Run `just generate` and `just sync-crds`. Review the API descriptions, defaults, enums and generated chart CRD.

## Build the Snowflake adapter

Implement observation first. Return a definite absence only when the query can establish it. Treat ambiguous authorization failures as errors. Use the existing identifier and SQL builder packages. Include the full overload signature when it contributes to identity.

Wire the typed client into `internal/controller/<kind>`. Resolve dependencies through the shared resolver and register namespace-qualified watches. The scope used for provider policy must match the identifier used to issue SQL.

Build targeted changes from desired fields, tracked removals and observed values. Only opt into full definitions after verifying Snowflake support and how omitted fields behave. Avoid retrying non-idempotent operations. Keep credentials, raw SQL and sensitive result values out of errors and events.

## Register and test

Register the controller with the manager, update RBAC, and include a minimal example in `config/samples`. Verify all of the following before publishing the resource.

- Happy path through create, verification, update and deletion.
- Existing object rejection, explicit adoption, observation and orphaning.
- Missing and terminating dependencies, denied scopes, target changes and stale events.
- Drift, failed verification, immutable changes and cleanup errors.
- Kubernetes admission, rendered chart and generated reference.

Run the commands in [Development](@/development.md). Check real DDL separately in an isolated Snowflake account before relying on its semantics.
