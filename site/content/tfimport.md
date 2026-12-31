+++
title = "Review a Terraform import"
description = "Convert a local Terraform state snapshot into a protected inventory and observe existing Snowflake objects before a manual transfer."
weight = 105
[extra]
group = "Manage resources"
+++

Use `tfimport` to review which Snowflake objects a Terraform state snapshot describes. The command works offline and never connects to a state backend or changes ownership. It produces observation manifests and a private mapping for manual review.

## Prepare a snapshot

Use Linux or macOS. Obtain a protected copy of a raw [Terraform state snapshot](https://developer.hashicorp.com/terraform/language/state) in version 4 format. The CLI rejects plans and `terraform show -json` output. Keep your snapshot outside the repository. Treat every input, mapping and generated manifest as sensitive.

Select a snapshot with one managed Snowflake provider configuration. Verify the provider alias, workspace, backend, account and region yourself. The target `-provider` is the name of a Snowplane ProviderConfig in `-namespace`. The converter cannot verify that these two providers point to the same account.

```sh
go build -o ./bin/tfimport ./cmd/tfimport
./bin/tfimport -state "$HOME/private/terraform.tfstate" \
  -namespace snowplane-system -provider default -check
umask 077
work=$(mktemp -d)
work=$(cd "$work" && pwd -P)
./bin/tfimport -state "$HOME/private/terraform.tfstate" \
  -namespace snowplane-system -provider default -out "$work/review"
```

Start with `-check` to validate the input and serialization without publishing artifacts. An exit code of zero with `outcome: checked` means the input converted. It says nothing about write access to an output path or the live account. Run again with `-out` instead of `-check` to publish the bundle.

Use physical paths. The converter refuses symlink traversal, existing output paths and filesystems that lack exclusive directory rename. It stages both files under a private sibling directory, verifies their contents and publishes the pair in one rename. After a forced interruption, check whether the final directory exists. A private `.tfimport-*` directory may remain in the parent. Inspect and discard incomplete staging data after confirming no importer is running. Always use a new directory for the next run.

## Read the result

| Exit | Result | Next step |
| --- | --- | --- |
| 0 | `checked` | Inspect the counts before requesting a bundle. |
| 0 | `published` | Review `report.json` and `manifests.yaml` in the new directory. |
| 2 | Blocked inventory | Resolve the reason codes. No bundle was published. |
| 1 | Usage or I/O error | Check flags, paths, permissions and filesystem support. Existing destinations are preserved. |

The JSON summary counts input instances, converted instances, excluded data sources, blockers and candidate Kubernetes objects. One grant can account for several objects. For a decoded inventory, `converted + excludedData + blocked` equals `instances`. Console output omits addresses, source values and paths. The protected report lists exact source addresses, target identity components, Kubernetes names and snapshot lineage and serial when present.

- `nameCollision`, `duplicateTarget` or `duplicateAddress` means distinct entries cannot be mapped safely. The tool never chooses a winner or invents a suffix.
- `missingDatabase` means a schema or database grant lacks a matching database in the reviewed set. Verify case and scope, including quoted names.
- `unsupportedResource`, `unsupportedAttribute` and `invalidGrant` require a separate migration strategy for the affected resource. Preserve the authoritative state. Never edit it to force a conversion.
- `invalidState` covers an unknown format, invalid JSON or ambiguous input fields. `multipleProviders` and `invalidProvider` require a single supported source provider configuration. Deposed and tainted instances require prior review in Terraform.

## Supported mappings

The source must identify one Snowflake provider from the Terraform or OpenTofu registry. Indexes, including string keys, and module paths are retained in the private report. Quoted Snowflake names keep their spelling. Snowplane supplies SQL quoting. Dotted components, unusable Kubernetes names and ambiguous mappings block conversion.

| Terraform resource | Observation scope |
| --- | --- |
| [Database](https://github.com/snowflakedb/terraform-provider-snowflake/blob/main/docs/resources/database.md) | Name, comment, retention, transient mode, collation, catalog, external volume, character replacement, storage serialization and logging settings |
| [Schema](https://github.com/snowflakedb/terraform-provider-snowflake/blob/main/docs/resources/schema.md) | A database in the same snapshot, name, comment, retention, transient and managed access settings, collation, character replacement, storage serialization and logging settings |
| [Warehouse](https://github.com/snowflakedb/terraform-provider-snowflake/blob/main/docs/resources/warehouse.md) | Name, size, type, comment, scaling, suspension, query acceleration, concurrency, timeouts, generation or resource constraint |
| [Grant to an account role](https://github.com/snowflakedb/terraform-provider-snowflake/blob/main/docs/resources/grant_privileges_to_account_role.md) | One database and an existing named role. Explicit `USAGE`, `MONITOR`, `CREATE SCHEMA` or `MODIFY` privileges only. Review each grant option individually. |

Unknown consequential settings block the bundle. This includes other managed types, replication, wildcard grants and strict privilege management. The converter excludes Terraform private metadata, timeouts, IDs, provider parameter records, SHOW and DESCRIBE outputs. It checks fully qualified names against the components where available. Provider fallback markers such as `default` for optional booleans and `-1` for warehouse suspension or query acceleration scale are omitted. Explicit zero and false are preserved.

## Transfer ownership with one writer

1. Review the report against your source inventory and check for existing Kubernetes resources with the same names. Run `kubectl apply --dry-run=server --validate=strict -f "$work/review/manifests.yaml"`. Stop on any conflict. Never apply the bundle over an existing managed resource.
2. Apply only the reviewed observation manifests in a sandbox. Keep `spec.managementPolicies.observeOnly: true` and `spec.deletionPolicy: Orphan`. Verify each resolved name, account, region, owner and grant using the intended provider role. Check the latest generation and [observed conditions](@/architecture.md).
3. Stop Terraform automation and other writers. Back up the current state privately. Recheck workspace, backend, lineage, serial and live object identities. If anything changed, repeat the review from a fresh snapshot. Keep Snowplane in observation mode.
4. Compare the report’s addresses with the exact output of `terraform state list`. String indexes can include literal quotes, `${` and `%{`. The report uses HCL escaping. Keep these addresses as data. Detach the approved resources without destroying them. Terraform supports [reviewable removal with `destroy = false`](https://developer.hashicorp.com/terraform/language/state/remove). Inspect the full plan, including all indexed instances. Stop if anything will be created, updated or destroyed unexpectedly. Verify the resulting state and plan.
5. Confirm the same objects still exist. In a separate reviewed manifest set `spec.managementPolicies.observeOnly: false` and `spec.managementPolicies.adoptionPolicy: adopt`. Retain `spec.deletionPolicy: Orphan`. Start with parents, then verify every child's [binding](@/annotations.md) and actual privileges. Review any late-initialized fields before resuming automation.

If adoption fails, keep both writers stopped. Inspect the live target and state history, then establish one owner deliberately. To return to Terraform, first confirm that Snowplane has released management while retaining the external object. Review the restore or import plan against the backup before restarting Terraform.
