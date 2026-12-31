+++
title = "Development setup"
description = "Build and test Snowplane locally, generate CRDs and preview the documentation site."
weight = 260
[extra]
group = "Develop"
+++

Use the Go version declared in `go.mod` and a recent just installation. The controller entry point is `cmd/manager`. Run commands from the repository root.

## Local checks

```sh
just --list
go test ./internal/controller/reconciler ./internal/provider
go test -race ./...
just lint vet security
just build
```

`just security` runs a pinned [govulncheck](https://go.dev/doc/security/vuln/) with the active Go toolchain. It needs access to the Go vulnerability database and the scanner module on first use. A separate global scanner installation is unnecessary.

Run `just test-integration` with `setup-envtest` and `jq` on your PATH. The suite uses a local Kubernetes 1.35 API server, etcd and fake Snowflake services. Set `KUBEBUILDER_ASSETS` to reuse an existing installation.

For a real account, [configure the local credentials](https://github.com/hupe1980/snowplane/tree/main/test/e2e) and run `just test-live-read` to verify identity and read metadata. The separate `just test-e2e` suite changes Snowflake objects and can incur charges.

## Generated files

Edit the source types and registration metadata. Keep generated accessors, deep-copy methods, manifests and chart copies in sync.

```sh
just generate
just sync-crds
just verify-crds verify-fieldexport-kinds verify-helm
```

## Design boundaries

The shared reconciler owns bindings, policy transitions and status. Adapters define external identity and implement observation and typed writes. Provider resolution authorizes each operation and isolates cached clients. Read the [lifecycle](@/architecture.md) before introducing new retries or finalizer paths.

## Website

Install Zola 0.23.6. Edit Markdown in `site/content` and templates in `site/templates`. Run `just site-serve` for live preview and `just site-check` before submitting. The build regenerates reference pages from the CRDs.
