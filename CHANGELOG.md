# Changelog

## [v0.1.2](https://github.com/hupe1980/snowplane/compare/v0.1.1...v0.1.2) · 2026-12-31

- StreamOnTable qualifies its source table with the database and schema so creation works without a session default.
- Live tests check database adoption, retention and deletion of explicitly managed child resources.

## [v0.1.1](https://github.com/hupe1980/snowplane/compare/v0.0.13...v0.1.1) · 2026-12-31

Follow the [upgrade guide](site/content/upgrade.md) before applying CRDs. The release includes a digest-pinned Helm chart, manifests, checksums and a per-operation support report.

### Breaking changes

- **Deletion defaults to `Orphan`.** Check stored `Delete` values before upgrading. Database, Schema, SharedDatabase and SecondaryDatabase require retention. Remove `force-destroy`.
- **Provider access is local by default.** Replace namespace selectors and wildcards with [explicit Schema delegation](site/content/enterprise-multi-tenancy.md). Credentials must be local. Role restrictions include overrides. Database and schema names match exact case.
- **Existing objects require explicit adoption.** Creation is exclusive. Writes require a confirmed provider and target identity. Refresh parent observations and delivery approvals after credential rotation.
- **Updates use targeted changes by default.** Remove `createOrAlter` from Database, Schema, Warehouse and Streamlit. Dynamic table query edits require a full definition and may reinitialize the table.
- **Streamlit sources are immutable.** Replace URL-based checks with version evidence. Read integration names as a sorted array. Removing a managed list can withdraw access.
- **SQLStatement accepts one statement per operation.** Remove `idempotent`. Execution and reversal text are immutable.
- **Snowflake Secret values use local references.** Migrate to `passwordRef`, `secretStringRef` and `oauthRefreshTokenRef`. Rotate previously exposed values.
- **FieldExport claims individual keys.** Label existing targets `app.kubernetes.io/managed-by=snowplane-fieldexport` and select unused keys. Grant write access explicitly.
- **Terraform import is offline.** Supply a provider, namespace and new output directory. Review the [handoff](site/content/tfimport.md) manually. State-removal scripts and Windows binaries are no longer provided.
- Building from source requires Go 1.26 or later.

### Added

- Read-only DBTProject observations, independent [dbt reviews](site/content/dbt-projects.md) and an experimental [release command](site/content/dbt-release.md).
- [Streamlit preview checks](site/content/streamlit.md), [delivery checks](site/content/delivery-checks.md) and `tfimport -check` for offline validation.
- Field comparisons for Database, Schema, Warehouse and Streamlit. Local health probes operate independently of Snowflake availability.
- Searchable documentation and sample manifests for all 89 API kinds.

### Fixed

- The install check verifies the image index inside a wrapped OCI archive. This check blocked publication of `v0.1.0`.
- Role-restricted Snowflake tokens can connect when the session confirms secondary roles are disabled. Use `just test-live-read` to verify a local connection.
- New warehouses default to `STANDARD` so size and auto-suspend apply even on accounts that default to adaptive compute.
- Ownership reservations prevent competing claims. Uncertain writes stop for review. Remote cleanup requires a fresh observation.
- Credential changes wake dependents. Parent updates reach the correct shard. Watch events resume work after finalizer changes.
- Dynamic table query edits, transient storage detection, quoted warehouse monitor names and SQL containing quoted semicolons reconcile correctly.
- Streamlit preserves omitted entry points and blocks integration changes when secret bindings or missing metadata make removal unsafe.

### Security

- Replaced providers and credentials invalidate stale clients. Failed role resets discard the connection.
- Drift summaries omit values. FieldExport blocks sensitive paths from ConfigMaps and preserves unrelated keys.
- Updated the Snowflake driver to v2.4.1 for [GO-2026-6665](https://pkg.go.dev/vuln/GO-2026-6665).

## Earlier development tags

| Tag | Date | Highlights |
| --- | --- | --- |
| [v0.0.13](https://github.com/hupe1980/snowplane/tree/v0.0.13) | 2026-03-16 | Standardized how controllers fill omitted settings from Snowflake and added drift comparison tests. |
| [v0.0.12](https://github.com/hupe1980/snowplane/tree/v0.0.12) | 2026-03-15 | Improved SQLStatement error and reconciliation tests. |
| [v0.0.11](https://github.com/hupe1980/snowplane/tree/v0.0.11) | 2026-03-10 | Added hash-based controller sharding for horizontal scaling. |
| [v0.0.10](https://github.com/hupe1980/snowplane/tree/v0.0.10) | 2026-03-08 | Added AuthenticationPolicy and fixed secure view and warehouse state handling. |
| [v0.0.9](https://github.com/hupe1980/snowplane/tree/v0.0.9) | 2026-03-02 | Added notification integrations, TagAssociation, kro compositions and provider operation timeouts. |
| [v0.0.8](https://github.com/hupe1980/snowplane/tree/v0.0.8) | 2026-02-28 | Added streams, provider role allowlists, network policies and per-account and per-controller rate limits. |
| [v0.0.7](https://github.com/hupe1980/snowplane/tree/v0.0.7) | 2026-02-26 | Added alerts and account and database role assignments. |
| [v0.0.6](https://github.com/hupe1980/snowplane/tree/v0.0.6) | 2026-02-26 | Expanded resource lifecycle tests. |
| [v0.0.5](https://github.com/hupe1980/snowplane/tree/v0.0.5) | 2026-02-26 | Propagated errors when building Snowflake identifiers. |
| [v0.0.4](https://github.com/hupe1980/snowplane/tree/v0.0.4) | 2026-02-25 | Added security integration reconciliation and revised workload identity guidance. |
| [v0.0.3](https://github.com/hupe1980/snowplane/tree/v0.0.3) | 2026-02-25 | Unified observation handling for users, views and warehouses. |
| [v0.0.2](https://github.com/hupe1980/snowplane/tree/v0.0.2) | 2026-02-24 | Added database connection pool metrics. |
| [v0.0.1](https://github.com/hupe1980/snowplane/tree/v0.0.1) | 2026-02-23 | Initial operator, admission checks, deployment configuration and release workflow. |
