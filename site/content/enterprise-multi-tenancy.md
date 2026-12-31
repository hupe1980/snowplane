+++
title = "Teams and accounts"
description = "Choose local or delegated Snowflake access. Pin a feature team's namespace and database, verify account identity and promote changes independently."
weight = 180
[extra]
group = "Operate"
+++

Use a dedicated Snowflake principal and ProviderConfig for each access boundary. A Kubernetes namespace decides who can submit a request. Snowflake grants decide what the session can do. Enforce both.

## Choose a layout

| Owners | One account | Multiple accounts |
| --- | --- | --- |
| One team | Keep a provider, its credentials and its resources together. Omit namespace lists. | Create separate roots and credentials for test and production. Keep references local to each root. |
| Platform and feature teams | The platform owns the Database and a dedicated provider per team. Delegate one Schema under that database. | Repeat the delegation in each account with its own provider, namespace UID, parent UID and account identity. |

Start with the [local example](@/getting-started.md). Allow only the platform to manage providers, Secrets, grants, SQLStatement, FieldExport, admission configuration and controller Leases. Restrict writes to status and finalizers. A broad editor role can defeat these boundaries. Each provider role should have only the grants for its approved objects. Set `controller.allowedRoles` on the manager.

## Delegate one schema

Use the [paused delegated example](https://github.com/hupe1980/snowplane/blob/main/config/samples/delegated-team.yaml) as a starting point. The platform owns `platform/product`, a Ready Database for `PRODUCT`. It also owns `platform/orders`, a **separate** ProviderConfig for the Orders team. Use a dedicated namespace for the team. Do not install other usable providers there. The controller must watch both namespaces.

```sh
kubectl get namespace orders -o jsonpath='{.metadata.uid}'
kubectl get database product -n platform -o jsonpath='{.metadata.uid}'
kubectl get providerconfig default -n platform -o jsonpath='{.status.identity}'
```

Verify the account and region independently. In the example, replace the account, region, account locator, user and both UID placeholders. Store the dedicated key in `platform/orders-credentials`. Review the roles and keep the Schema paused until the provider is Ready and its measured identity matches the parent account.

The platform creates the initial resource. Kubernetes RBAC can restrict the name and verbs but cannot limit a patch to a specific field. If the Orders deployment identity should edit only `spec.comment`, install the [example admission policy and binding](https://github.com/hupe1980/snowplane/blob/main/config/admission/orders-schema-author.yaml) on Kubernetes 1.30 or later. It matches `system:serviceaccount:orders:author`, namespace `orders` and Schema `orders`. Adjust these values together before granting access. Test a comment edit and a denied pause change using that identity. Keep other identities and service account impersonation restricted.

Bind the feature team only to the named Schema editor in [the example Roles](https://github.com/hupe1980/snowplane/blob/main/config/rbac/orders-example.yaml). Keep reviewer access separate. Check other RoleBindings too. Kubernetes RBAC permissions add together.

After approval, the platform removes `spec.paused` on `orders/orders`. The author can then propose comment changes. The example grants no ability to change the parent or unpause an object.

The delegated path permits the approved name, parent, comment and restricted lifecycle settings. Raw parent names, role overrides, adoption, full-definition updates, destructive cleanup and other kinds are refused. Object-reference grants never authorize remote Secret reads. An empty namespace list permits local use only. Wildcards and namespace selectors cannot enroll a tenant.

## Migrate shared access

Pause remote work and inventory references before removing old selectors and wildcard grants. Separate provider credentials from application namespaces. Replace broad sharing with an approved provider for each delegated Schema. Recheck existing bindings before switching providers. A different provider UID requires review. Keep existing targets retained and avoid a second writer. Delegated authors cannot adopt an existing Schema.

## Verify and revoke

Check the measured locator and region in `status.identity` on both providers. Check `status.source` on the Database and Schema. An unavailable, paused, replaced or stale parent blocks dependent work. Replacing the tenant namespace or parent requires review and new UID pins.

After rotation, wait for `ProviderConfig.status.credentialVersion` to change and for each dependent’s `status.source.credentialVersion` to match it. This opaque identifier reflects the Secret UID and resource version. Workload identity uses `workload-identity`. Renew [delivery approvals](@/delivery-checks.md) for the new revision. A verified change wakes indexed dependents even if the provider stays Ready. An unchanged health check does not. Restrict access to the provider and its Secret to the platform team.

To revoke access, remove the delegation and withdraw its Snowflake privileges. Check query history for any request already dispatched. Policy checks cannot cancel SQL that reached Snowflake. Retaining an object releases the controller's responsibility and leaves the object and grants in the account.

For promotion, review the desired fields in Git, instantiate a new resource in the destination and validate the [delivery evidence](@/delivery-checks.md). Never copy status or reservations between accounts. Separate clusters need an external single-writer rule.
