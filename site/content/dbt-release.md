+++
title = "Release a dbt project from protected CI"
description = "Check a pinned Snowflake dbt release offline, qualify a target and recover an interrupted deployment without rerunning it."
weight = 115
[extra]
group = "Manage resources"
+++

Use `dbtrelease` to compare an effective plan with a platform approval. **Checks run offline by default. Live dispatch is experimental and requires account qualification.** The controller and Helm chart never run this command. To inspect an existing project, use [DBTProject](@/dbt-projects.md).

## Try the offline check

From a source checkout, run the following commands. No cluster or Snowflake login is needed.

```sh
go build -o bin/dbtrelease ./cmd/dbtrelease
bin/dbtrelease -plan hack/dbt-release-plan.example.json
```

The result is a stable ConfigMap name scoped to the physical account, region, database, schema and project. A dry run checks input shape and required assertions. It cannot verify current account state.

For a real review, have trusted CI export the [effective plan](https://github.com/hupe1980/snowplane/blob/main/hack/dbt-release-plan.example.json). Have a separate approver prepare a protected [approval](https://github.com/hupe1980/snowplane/blob/main/hack/dbt-release-approval.example.json). The example approval is deliberately expired. Never derive one document by copying the other or accept both from the same pull request.

```sh
bin/dbtrelease -plan plan.json -approval approval.json
```

`ApprovalMatched` means the request matches and the approval window is current. The [snapshot review key](@/dbt-projects.md#check-a-proposed-revision) cannot approve a launch. Use the same reviewed revision across environments with separate accounts, profiles, targets, approvals and journals.

### What the approver checks

- Use uppercase simple identifiers. `connection` routes to `ORG-ACCOUNT`. `account` is the expected locator from `CURRENT_ACCOUNT()`. Pin region, dedicated user, custom role and warehouse. Use a separate deployment identity from the controller.
- Use an existing Git repository in the project schema. Pin its HTTPS origin without credentials, a lowercase 40-digit commit and a relative directory. Use `.` for the root. Reject moving refs. Review that exact directory, including packages, hooks, `env.yml` and the effective profile. Keep secrets out of JSON.
- Verify that the profile selects the intended target and destination. Freeze competing writers, tasks and executions until verification or recovery finishes. The flags in the plan record checks made by trusted CI. The command cannot impose that freeze itself.
- Specify `autoCompile: false`, `defaultWriteback: false` and an empty `externalAccessIntegrations` list. Snowflake [defaults both switches to true](https://docs.snowflake.com/en/sql-reference/sql/create-dbt-project). [Deployment replaces live files](https://docs.snowflake.com/en/sql-reference/sql/alter-dbt-project). Check for unreviewed live edits before each release.

## Qualify one account

Before enabling writes, rehearse in an isolated project with the same account, role, runtime and repository setup. Prove that creation and deployment accept `@DB.SCHEMA.REPO/commits/<commit>/directory`, report the correct revision, and do not compile, download dependencies, execute code or write back. Rehearse a lost result. Verify the [DESCRIBE fields](https://docs.snowflake.com/en/sql-reference/sql/desc-dbt-project) and check query history. Leave dispatch disabled if any check is inconclusive.

A platform administrator maintains **one** durable journal per destination across all clusters. Pre-create the named ConfigMap in a protected namespace with only `qualification.json` in its data. Record a unique `id` for the rehearsal, exact `account`, `region` and `runtime`, an `expiresAt` Unix timestamp in seconds, and the verified booleans `mutableLive`, `commitPaths` and `noAutomaticActions`. Keep evidence outside the cluster. A true flag alone proves nothing.

Bind the approval to the namespace, ConfigMap UID, qualification ID, unique review ID and sequence. Use Unix seconds for `approvedAt` and `expiresAt`, at most an hour apart. Retain the journal across job restarts. Never let a GitOps sync erase `journal.json`. Reserve changes to qualification and journal lifetime for administrators.

## Run a qualified job

Restrict the job service account to `get` and `update` on that named ConfigMap. Enforce the allowed data change with admission. Only the receipt may change. Protect namespace access, job creation, image, inputs and key mounts. Anyone able to change the job can use its Snowflake credentials. Set `backoffLimit: 0` and `restartPolicy: Never`. [Kubernetes can start a job twice](https://kubernetes.io/docs/concepts/workloads/controllers/job/), so the command uses [resource version checks](https://kubernetes.io/docs/reference/using-api/api-concepts/) before issuing SQL.

After qualification, run this inside the protected job with a read-only mount of the deployment user's unencrypted RSA private key. The command uses in-cluster configuration only.

```sh
dbtrelease -apply -plan /inputs/plan.json -approval /review/approval.json \
  -key-file /credentials/rsa_key.p8
```

| Action | Required evidence | Snowflake effect |
| --- | --- | --- |
| `create` | Empty journal, sequence 1, empty `previousCommit` | Exclusive creation. Existing objects are never replaced. |
| `deploy` | Next sequence, prior verified commit, identical scope and a different reviewed revision | One `DEPLOY FROM` request. No settings changes. |
| `confirm` | Pending request, next sequence and a history review proving the attempted deployment succeeded | Read the attempted revision. |
| `restore` | Pending update, next sequence and a history review proving the prior deployment remains in effect | Read the previous verified revision. |

The job checks session identity and repository origin on a single connection. Updates require matching owner, `LIVE`, prior provenance and approved settings with no project-level environment override. A stage-only record must match the complete verified commit path. A Git URL alone cannot establish the directory.

`Verified` records matching deployment metadata. `AlreadyRecorded` means an identical approval was previously recorded. Neither result proves current file integrity or build success. Run validation independently and retain the result before promotion.

## Recover a held release

1. Keep writers frozen. Fence previous jobs and check Snowflake query history for in-flight work, the exact statement and its outcome. An error or timeout does not establish failure.
2. With `Pending`, provide a new approval and independent `historyReviewID`. Set `previousCommit` to the attempted commit. For `confirm` request that same commit. For `restore` request the earlier verified commit. Neither action submits DDL.
3. If creation cannot be confirmed, the journal is lost, or history is ambiguous, keep the hold and escalate to the platform owner. Never approve a pre-existing project based on matching metadata alone. Do not delete the journal to retry.
4. To roll back a verified deployment, authorize the prior commit as a new `deploy`. Review and test it separately. Changing project files cannot undo changes to data.
