+++
title = "Upgrade guide"
description = "Upgrade Snowplane CRDs and the Helm chart together. Preserve Snowflake objects, migrate credentials and verify ownership before resuming writes."
weight = 220
[extra]
group = "Operate"
+++

Choose one [release](https://github.com/hupe1980/snowplane/releases) for the CRDs, image and chart. Read the [changelog](https://github.com/hupe1980/snowplane/blob/main/CHANGELOG.md) and rehearse the upgrade in a sandbox.

## Prepare the cluster

1. Freeze GitOps syncs and other writers. Resolve pending deletions. Back up manifests and status securely and test the restore.
2. **Check stored deletion policies before updating CRDs.** Older clusters may have stored `Delete` even when omitted. Set `Orphan` on retained objects under the old API. Remove `force-destroy`. Database, Schema, SecondaryDatabase and SharedDatabase require retention. Review every remaining drop, revoke and SQL reversal.
3. Compare schemas with `kubectl diff --server-side -f config/crd/bases/`. Check Helm values, enabled controllers, Secret access and explicit RBAC bindings.

## Check manifests and automation

| Area | Action |
| --- | --- |
| Providers | Replace namespace selectors and wildcards with [delegation](@/enterprise-multi-tenancy.md). Keep credentials local. Check role overrides, exact database and schema names, account locator and region. |
| Ownership | Inspect `status.binding` and query history. For an unconfirmed claim, retain the object with `Orphan`, wait for finalization and observe it again before explicit adoption. Never copy status or delete a reservation to bypass a conflict. |
| Credentials | Move inline values to [local Secret references](@/production-guide.md#write-only-credentials) and rotate exposed credentials. Refresh [delivery approvals](@/delivery-checks.md) with the verified `credentialVersion`. |
| Updates | Remove `createOrAlter` from Database, Schema, Warehouse and Streamlit. Review [field differences](@/drift-detection.md) before removing managed values. |
| Streamlit | Replace URL checks with [version evidence](@/streamlit.md). Read `status.describeOutput.externalAccessIntegrations` as an array and check `externalAccessState` before treating an empty list as absence. |
| SQLStatement | Remove `idempotent` and split batches into one statement per operation. Plan replacements for changes to execution or reversal text. |
| FieldExport | [Label existing targets and select unused keys](@/resource-dependencies.md#export-a-status-value). Grant writes only in the target namespace. |
| Terraform | Use the [offline handoff](@/tfimport.md) to review grants and a no-destroy plan before relinquishing ownership. |

## Deploy and verify

Helm installs missing CRDs on first installation. Update the schemas explicitly on upgrades. Check the diff first and resolve field ownership conflicts deliberately.

```sh
kubectl apply --server-side -f config/crd/bases/
helm upgrade snowplane charts/snowplane -n snowplane-system -f values.yaml --wait
kubectl rollout status deployment/snowplane -n snowplane-system
kubectl get providerconfigs -A
```

Pin the reviewed image in `values.yaml`. Check a provider and a representative resource for each access boundary. Verify the current generation's conditions, binding and actual Snowflake state before resuming automation.

## Rollback

A Deployment rollback cannot undo a Snowflake change or restore deleted CRDs. Stop conflicting writers, preserve the current state and determine whether the prior controller understands every stored resource. Restore compatible manifests and controllers in a sandbox before rolling back production. Never delete a CRD as an upgrade step.
