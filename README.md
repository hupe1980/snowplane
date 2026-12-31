# Snowplane

[![CI](https://github.com/hupe1980/snowplane/actions/workflows/ci.yml/badge.svg)](https://github.com/hupe1980/snowplane/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

Snowplane is an open source Kubernetes operator for Snowflake. Define databases, schemas, warehouses, roles and grants in YAML. Apply them with kubectl, Argo CD or Flux and inspect drift and status in Kubernetes.

[Quickstart](https://hupe1980.github.io/snowplane/getting-started/) · [Examples](config/samples/README.md) · [Helm](https://hupe1980.github.io/snowplane/helm-chart/) · [API reference](https://hupe1980.github.io/snowplane/api-reference/) · [Operations](https://hupe1980.github.io/snowplane/production-guide/)

**Prerelease.** Use the image, CRDs and chart from the [same release](https://github.com/hupe1980/snowplane/releases). Check `support.json` for verification limits. Before upgrading, review the [breaking changes](CHANGELOG.md) and [migration steps](site/content/upgrade.md).

## Inspect an existing database

From the repository root, install in a local kind cluster named `kind`. Use a sandbox account and a role with read access to the database.

```sh
just docker-build
kind load docker-image ghcr.io/hupe1980/snowplane:dev
helm upgrade --install snowplane charts/snowplane \
  -n snowplane-system --create-namespace --wait --timeout 5m \
  --set image.tag=dev --set watchNamespaces=snowplane-system
```

[Configure a provider](site/content/getting-started.md) named `default` in `snowplane-system`. Set `spec.name` in [the observation example](config/samples/database_observe_only.yaml) to a database the role can see. Keep its exact spelling.

```sh
kubectl apply -f config/samples/database_observe_only.yaml
kubectl wait -n snowplane-system --for=condition=Ready database/observed-database --timeout=2m
kubectl describe database/observed-database -n snowplane-system
```

## Choose how much to manage

| Intent | Manifest | Effect |
| --- | --- | --- |
| Read an existing database | [Observe only](config/samples/database_observe_only.yaml) | Reports status without taking ownership |
| Create a new database | [Basic database](config/samples/database_basic.yaml) | Refuses an existing object by default |
| Take over an existing object | [Adoption](config/samples/database_adopt.yaml) | Requires a visible existing target and permits subsequent changes |
| Report drift | [Detect only](config/samples/warehouse_detect_only.yaml) | Reports external drift while still allowing desired changes |
| Keep a managed object after removing its manifest | `spec.deletionPolicy: Orphan` | Default. Releases management without issuing a drop |

Database, Schema, SharedDatabase and SecondaryDatabase always retain their targets. Check [deletion policies](site/content/annotations.md#pause-and-delete) before enabling GitOps pruning. Keep one writer per target across clusters and tools.

## Common tasks

- [Review a Terraform import](site/content/tfimport.md) offline. Inspect the generated read-only manifests before transferring ownership.
- [Compare managed fields](site/content/drift-detection.md) and [verify a deployment](site/content/delivery-checks.md) before downstream jobs run.
- Inspect [dbt projects](site/content/dbt-projects.md) or [Streamlit previews](site/content/streamlit.md). The controller never deploys dbt or activates a Streamlit app.
- [Set up team access](site/content/enterprise-multi-tenancy.md). Restrict ProviderConfig, FieldExport and [SQLStatement](site/content/sql-statement.md) permissions.
- [Troubleshoot reconciliation](site/content/troubleshooting.md). Check Snowflake query history before retrying an uncertain operation.

## Develop

Use the Go version in [go.mod](go.mod). See [development setup](site/content/development.md) for prerequisites.

```sh
just ci
just test-integration
just site-check
```

Integration tests use a local Kubernetes API server and fake Snowflake services. For a real account, [run a read-only check](test/e2e/README.md#read-metadata-locally) with `just test-live-read`. The separate end-to-end suite can change objects and incur charges.

[Contributing](site/content/contributing.md) · [Adding a resource](site/content/adding-a-resource.md) · [Apache 2.0 license](LICENSE)
