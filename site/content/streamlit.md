+++
title = "Streamlit delivery"
description = "Inspect a Snowflake Streamlit app, distinguish live version presence from viewer access and review a preview independently."
weight = 112
[extra]
group = "Manage resources"
+++

Snowplane manages [Streamlit object metadata](@/reference/streamlit.md). A successful reconciliation tells you about the object. **Verify the live version and viewer access separately.** Snowplane never opens the app as its owner or activates, replaces or aborts a live version.

## Inspect an app

Use an existing provider with access to the app and its parents. This example reads metadata without changing the app.

```yaml
apiVersion: snowplane.hupe1980.github.io/v1alpha1
kind: Streamlit
metadata:
  name: sales-preview
  namespace: preview
spec:
  providerRef:
    name: preview
  name: SALES_PREVIEW
  databaseName: SANDBOX
  schemaName: APPS
  warehouseName: PREVIEW_WH
  managementPolicies:
    observeOnly: true
  deletionPolicy: Orphan
```

```sh
kubectl get streamlit sales-preview -n preview
kubectl describe streamlit sales-preview -n preview
```

Check the current generation and `Ready` first. If observation failed, previous metadata can be stale.

| Signal | How to interpret it |
| --- | --- |
| `status.describeOutput.versionState: LivePresent` | Snowflake returned a nonempty live location. The controller discards the location. |
| `status.describeOutput.versionState: VersionUnknown` | The live marker was absent, empty, unreadable or unsupported. This does not establish that the app has never been live. |
| `status.describeOutput.runtime` | `Warehouse`, `Container`, `LegacyRoot` or `Unknown`. Legacy root apps lack versioned delivery metadata. |
| `status.describeOutput.lastVersionGitCommitHash` | A historical Git revision when Snowflake supplies one. A live file can change independently. |
| `status.describeOutput.externalAccessState` | `NoneReported` means explicit empty integration and secret collections. `IntegrationsOnly` lists integration names. `SecretsPresent` hides bindings. `Unknown` means the inspection was inconclusive. |
| `status.comparison` | Compares managed metadata, including the case-sensitive filename, warehouse and requested network integrations. A match says nothing about app contents. |
| `LiveVersion` condition | True only for a reported live location. Otherwise its status is Unknown. |
| `ViewerReady` condition | Unknown. Authorize and test a viewer separately. |

[DESCRIBE STREAMLIT](https://docs.snowflake.com/en/sql-reference/sql/desc-streamlit) distinguishes writable live files from the last recorded source. Keep private locations, source files and connection details out of shared diagnostics.

## Change managed fields

Keep `observeOnly` on the preview inspector. For a separately managed app, check [field differences](@/drift-detection.md) before applying changes.

| Change | Effect |
| --- | --- |
| Change `mainFile` | Sets the exact root filename. Removing this field keeps the current entry point. Snowflake has no `UNSET MAIN_FILE`. |
| Set `externalAccessIntegrations` | Supply unique, simple identifiers. Case matters and order does not. The controller does not import unrequested integrations during adoption. |
| Remove a previously managed integration list | Requests `UNSET EXTERNAL_ACCESS_INTEGRATIONS`. A list that was never managed is left alone. |
| Change integrations with secret bindings or missing evidence | The change stays pending. Review the app and secret dependencies with its owner. Snowplane never removes secrets to force a network change. |

If `status.comparison.outcome` is `Incomplete`, check the inspection role's privileges and `DESCRIBE STREAMLIT` in a private session. A missing column or SQL NULL cannot prove a list is empty. After a write, the controller waits for a confirming read. A persistent mismatch requires [manual review](@/architecture.md#cleanup-and-recovery).

## Review a preview

1. Use a separate sandbox provider, database, schema, app name, warehouse and restricted owner role. Supply sanitized test data. Review all grants, network integrations and connections. Stop if the preview depends on production.
2. Review one immutable Git revision. Copy its files to a dedicated internal named stage directory. Record the revision, artifact digest and review decision in the protected delivery system. Keep the staged files unchanged during review.
3. For a newly managed preview, use a fresh object name, remove `observeOnly` and set `spec.from` to an internal stage path such as `@SANDBOX.APPS.REVIEWED/release_42`. Set `spec.mainFile` to the exact root filename, including case. The warehouse runtime requires a filename without directories.
4. [CREATE STREAMLIT](https://docs.snowflake.com/en/sql-reference/sql/create-streamlit) copies the files once. Changing staged files has no effect on a running app. Snowplane rejects changes to `spec.from` after creation. Review a new app when the source changes.

## Restrict preview inspection

For an **existing sandbox app**, use the [review manifest](https://github.com/hupe1980/snowplane/blob/main/config/samples/streamlit-preview/review.yaml) with the optional [admission policy](https://github.com/hupe1980/snowplane/blob/main/config/admission/streamlit-preview.yaml) on Kubernetes 1.30 or later. The policy reserves **all Streamlit resources in the `preview` namespace** for observation of `SANDBOX.APPS.SALES_PREVIEW` using the local `preview` provider and `PREVIEW_WH`. It denies source, role and egress settings. It does not create an app or grant viewer access.

1. Reserve a clean namespace. Restrict changes to the provider, credential, policy and binding to the platform team. Set the sandbox account and a dedicated inspector principal. Keep its credentials separate from the app owner and viewer.
2. Install the policy and binding first. Verify that a server-side dry run changing the warehouse to `PROD_WH` is denied. Then test the approved manifest from the repository root.

   ```sh
   kubectl apply --dry-run=server -f config/samples/streamlit-preview/review.yaml
   ```

3. Apply the reviewed configuration and check the measured account and region in `ProviderConfig.status.identity`. Independently inspect the actual app owner, warehouse, connections and data grants in Snowflake. Admission checks submitted fields only. An existing app can access data that its Kubernetes manifest never mentions.

## Activate and verify independently

A newly created app can exist before its first activation. Snowflake supports [ADD LIVE VERSION FROM LAST](https://docs.snowflake.com/en/sql-reference/sql/alter-streamlit), and opening an app as its owner can create a live version. Coordinate a single authorized deployer and exclude concurrent edits before any initial activation.

Snowplane leaves this step to the reviewed deployment workflow. An empty marker cannot prove positive absence, and the activation statement cannot require the exact reviewed source revision. If another owner may have changed the app, or a request has an unknown outcome, stop and inspect query history and current state. Never retry based on a missing marker.

Use a separate low-privilege viewer to open the preview. Exercise approved data and verify access boundaries under the app's [owner rights](https://docs.snowflake.com/en/developer-guide/streamlit/object-management/owners-rights). If viewer evidence is missing or fails, stop promotion. Keep the production app and grants unchanged.

## Check viewer evidence in CI

The [preview filter](https://github.com/hupe1980/snowplane/blob/main/hack/check-streamlit-preview.jq) compares an approval, current Kubernetes state and an independent viewer report. Keep both records outside the pull request author's control. Replace the example identities and timestamps.

1. **Approve the sandbox.** In [approval.json](https://github.com/hupe1980/snowplane/blob/main/hack/streamlit-approval.example.json), pin app and provider UIDs and generations, credential version, account locator, region, owner and inspector roles, viewer, fixture and artifact digest. Use a fresh review ID and Unix seconds for the approval window.
2. **Verify live files.** Freeze edits. Read the Streamlit and ProviderConfig, then compare live files with the approved digest using the same packaging procedure. Stop if files or the freeze cannot be verified.
3. **Test as a viewer.** Use a separate user and a role distinct from the owner and inspector. Verify rendering, the sanitized fixture and denial of production data in the app's execution context. A viewer login alone cannot prove data isolation.
4. **Record results.** Have trusted CI export [viewer.json](https://github.com/hupe1980/snowplane/blob/main/hack/streamlit-viewer.example.json) with the review ID, app UID, inspected `metadata.resourceVersion` and completion time. Treat unavailable checks as failed.

Run from the matching repository checkout with Bash, jq and read-only access to the named objects.

```bash
set -euo pipefail
group=snowplane.hupe1980.github.io
app=$(kubectl -n preview get "streamlits.$group" sales-preview -o json --request-timeout=10s)
provider=$(kubectl -n preview get "providerconfigs.$group" preview -o json --request-timeout=10s)
viewer=$(cat viewer.json)
printf '%s\n' "$app" "$provider" "$viewer" |
  jq -cse --slurpfile approved approval.json -f hack/check-streamlit-preview.jq
```

On success, the filter prints one correlation key with the review ID, app UID and resource version. A failed check exits nonzero and names the area to review. Refresh evidence when the app changes or the report reaches 15 minutes. A revised provider, rotated credential or expired approval requires renewed review. Never copy a new resource version into an old report.

The filter requires a local warehouse app, explicit empty external access, a provider restricted to the approved database and schema, and current matching observations. It accepts simple ASCII names and uppercase role identifiers. It cannot authenticate files, test the viewer, enforce a freeze, change status or grant permission. Protect the runner and both input records. Keep credentials, raw query output and app URLs out of the reports.

## Promotion and cleanup

For promotion, review the same artifact independently in the production delivery workflow. Assign a preview expiry and a cleanup owner. The example uses `Orphan`, so removing the Kubernetes object retains the Snowflake app. Review retained apps, grants, staged artifacts and warehouse charges during cleanup.
