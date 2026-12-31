# Review a Terraform handoff

`tfimport` converts a single-provider raw Terraform v4 snapshot into an offline review bundle. It never runs Terraform, contacts Snowflake or modifies state. Standard output contains JSON counts and reason codes only.

From the repository root, try the [synthetic fixture](testdata/handoff.tfstate.json) on Linux or macOS.

```sh
go build -o ./bin/tfimport ./cmd/tfimport
./bin/tfimport -state cmd/tfimport/testdata/handoff.tfstate.json \
  -namespace snowplane-system -provider default -check
work=$(mktemp -d)
work=$(cd "$work" && pwd -P)
./bin/tfimport -state cmd/tfimport/testdata/handoff.tfstate.json \
  -namespace snowplane-system -provider default -out "$work/review"
```

`-check` prints a JSON summary and writes nothing. Use exactly one of `-check` and `-out`. A successful `-out` run creates `report.json` and `manifests.yaml` together. This example converts four managed instances into five objects and records one excluded data source. Every manifest sets `observeOnly: true` and `deletionPolicy: Orphan`. Protect both files. They include private identifiers and may contain sensitive comments.

Use a new local directory for every review. Exit 2 means the snapshot needs attention. Exit 1 indicates a usage or filesystem issue. See [supported mappings, diagnostics and the handoff procedure](../../site/content/tfimport.md) before applying manifests or detaching ownership.

Run `go test -race ./cmd/tfimport` for the converter and `just test-integration` for strict API admission and grant observation.
