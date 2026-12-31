+++
title = "Inspect dbt projects"
description = "Compare a Snowflake dbt project's reported deployment with a reviewed Git revision and settings without running project code."
weight = 114
[extra]
group = "Manage resources"
+++

Use a `DBTProject` to check what Snowflake reports about a project deployed by your release process. The controller reads [DESCRIBE DBT PROJECT](https://docs.snowflake.com/en/sql-reference/sql/desc-dbt-project). It cannot create, deploy, execute, compile, fetch dependencies for or drop a project. Deleting the Kubernetes object leaves the Snowflake project in place.

## Before you start

- Give the inspection role `MONITOR` on the dbt project and access to its parent database and schema. Confirm the ProviderConfig targets the intended Snowflake account.
- Identify a Ready `GitRepository` in the same Kubernetes namespace, using the same ProviderConfig, database and schema. Its observed name and HTTPS origin must match its spec. Use a URL without embedded credentials, query parameters or fragments. The inspector reads repository metadata through Kubernetes. It never clones the repository.
- Select the exact project, full lowercase Git commit, reviewed project directory, default target and [dbt runtime](https://docs.snowflake.com/en/user-guide/data-engineering/dbt-projects-on-snowflake-dbt-core-versions). Use `.` for the repository root. The directory records review intent. Deployment history cannot verify it independently.
- Keep profiles, secrets, repository locations and build output outside this resource. The commit and target are visible to readers of the spec.

## Inspect an existing deployment

Copy `config/samples/dbtproject_basic.yaml` and replace the example values. Supply each parent by its exact name or a [resource reference](@/resource-dependencies.md). The repository reference is always local.

```yaml
apiVersion: snowplane.hupe1980.github.io/v1alpha1
kind: DBTProject
metadata:
  name: orders
  namespace: snowplane-system
spec:
  providerRef:
    name: default
  deletionPolicy: Orphan
  managementPolicies:
    observeOnly: true
  name: ORDERS
  databaseName: MY_DATABASE
  schemaName: MY_SCHEMA
  repositoryRef:
    name: gitrepository-sample
  commit: "0123456789abcdef0123456789abcdef01234567"
  projectDirectory: orders
  runtime: "1.12.3"
  target: test
```

```sh
kubectl apply --dry-run=server -f orders.yaml
kubectl apply -f orders.yaml
kubectl get dbtprojects orders -n snowplane-system
kubectl describe dbtproject orders -n snowplane-system
```

Inspect the latest conditions and generation before reading `status.deploymentState`. `Ready=True` means Snowplane could inspect the project. A visible mismatch is a successful observation. On a read error, check the project spelling and privileges, then check whether the repository is current and in scope.

| Deployment state | What to check |
| --- | --- |
| `DeploymentObserved` | The reported Git URL, commit, runtime and target match. Snowflake reports automatic compilation and default writeback disabled, no project-level environment override and no external access integrations. Confirm file contents and build evidence separately. |
| `ProvenanceUnavailable` | The metadata cannot establish a full comparison. A workspace deployment, a Git stage URL alone or an incomplete commit can produce this result. |
| `LegacyVersionModel` | The version differs from `LIVE`. Check the account's supported project model. |
| `SourceMismatch` | Compare the repository origin against the deployment record in Snowflake. The URL comparison is exact. |
| `RevisionMismatch` | Review `status.observedCommit` against the expected revision. |
| `SettingsMismatch` | Compare runtime, default target, default environment, automatic compilation, default writeback and external access settings in Snowflake. |

The inspector checks deployment settings before reporting a revision mismatch. A different commit with automatic compilation enabled produces `SettingsMismatch`. Status can include a full commit even when other evidence is missing. Raw deployment JSON, repository URLs, user names and driver messages are excluded.

## Check a proposed revision

Use the [review filter](https://github.com/hupe1980/snowplane/blob/main/hack/check-dbt-review.jq) in CI before handing a revision to a release reviewer. It reads four snapshots and prints one JSON key on success. A stale snapshot, an unexpected option or an unsafe setting stops the check. It supports a local, non-delegated provider with no role override.

1. Have the reviewer record the expected identities, generations, credential version and settings in a protected `approval.json`. Start with the [example approval](https://github.com/hupe1980/snowplane/blob/main/hack/dbt-approval.example.json). Use a new review ID for each decision. Never generate the approval from the job under review.
2. Pause execution in your release system and confirm that the freeze holds. Have a trusted job export `plan.json` with exactly two fields. Set `executionFrozen` to the verified boolean and populate `request` with the job's effective settings using the same fields as the example. Read these values independently of the approval. Include only the profile name. Keep credentials, profile contents and SQL out of both files.
3. Run this check from the checkout with `jq` and read access to the three objects. Replace the sample names and namespace.

```bash
set -euo pipefail
ns=snowplane-system
group=snowplane.hupe1980.github.io
project=$(kubectl -n "$ns" get "dbtprojects.$group" orders -o json)
repo=$(kubectl -n "$ns" get "gitrepositories.$group" gitrepository-sample -o json)
provider=$(kubectl -n "$ns" get "providerconfigs.$group" default -o json)
plan=$(cat plan.json)
printf '%s\n' "$project" "$repo" "$provider" "$plan" |
  jq -cse --slurpfile approved approval.json -f hack/check-dbt-review.jq
```

The check accepts `RevisionMismatch` for a proposed change and `DeploymentObserved` for a matching revision. It always rejects automatic compilation, default writeback and external access integrations, even if approved. [Snowflake can install dependencies during automatic compilation](https://docs.snowflake.com/en/sql-reference/sql/create-dbt-project).

Use the key to correlate reviews. It grants no permissions. The snapshots can become stale, and the filter cannot enforce the freeze or authenticate a plan. Recheck the live target and permissions in your release system immediately before any action. Repeat review after a credential change.

## Can a matching revision authorize deployment?

No. Snowflake's `LIVE` files can change independently. Check the actual files, effective profile, environment and build results separately. The inspection resource only compares metadata.

Use a separate identity to [review a release plan and recover interrupted deployments](@/dbt-release.md). Confirm the account, role, warehouse, schema, source directory and target in each environment.
