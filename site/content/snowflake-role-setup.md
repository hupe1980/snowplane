+++
title = "Snowflake roles"
description = "Create a dedicated Snowflake role, choose privileges by task and control role switching in Kubernetes."
weight = 40
[extra]
group = "Get started"
+++

Give the controller a dedicated service identity and grant privileges for the operations it performs. Use separate roles and providers for distinct environments. Keep administrator roles off the service account.

## Start with visibility

Ask an authorized administrator to create the role and assign it to the service user. The example uses an existing database and warehouse. Adjust names to match your sandbox.

```sql
CREATE ROLE IF NOT EXISTS SNOWPLANE_ROLE;
GRANT USAGE ON DATABASE INVENTORY TO ROLE SNOWPLANE_ROLE;
GRANT USAGE ON WAREHOUSE COMPUTE_WH TO ROLE SNOWPLANE_ROLE;
GRANT ROLE SNOWPLANE_ROLE TO USER SNOWPLANE_USER;
SHOW GRANTS TO ROLE SNOWPLANE_ROLE;
```

For [key-pair authentication](https://docs.snowflake.com/en/user-guide/key-pair-auth), register only the public key in Snowflake. Keep the private key in a protected Secret. For [OIDC](@/workload-identity.md) use the workload identity service user instead.

## Add privileges by task

| Task | Access to review |
| --- | --- |
| Observe existing objects | Visibility of the object and its parents. Verify the actual SHOW and DESCRIBE results. |
| Create a sandbox database | `CREATE DATABASE` on the account |
| Create schemas | `CREATE SCHEMA` on the intended database |
| Create tables | Parent usage and `CREATE TABLE` on the specific schema |
| Alter or drop existing objects | Ownership or appropriate delegated privileges for the exact operation |
| Manage grants | Review grant authority independently. Avoid broad `MANAGE GRANTS` unless necessary. |

Check [Snowflake's privilege reference](https://docs.snowflake.com/en/user-guide/security-access-control-privileges) for the exact resource and operation. An existing object can appear absent if the role cannot see it.

## Control role switching

Set `spec.role` on ProviderConfig. A resource's immutable `spec.useRole` selects a role available to the same user. When `controller.allowedRoles` is set, both the configured role and any override must be allowed. Review secondary roles as well. Namespace and name restrictions complement the Snowflake grants.

Validate a new role with an [observation](@/getting-started.md) before granting write access. Repeat the test after rotating credentials or changing role assignments.
