# Live Snowflake tests

`just test-integration` uses fake Snowflake services. The following commands connect to a real account.

## Read metadata locally

Run `just test-live-read` with `SNOWFLAKE_INTEGRATION=true`, `SNOWFLAKE_ACCOUNT` in `ORG-ACCOUNT` form, `SNOWFLAKE_USER` and `SNOWFLAKE_ROLE`. Supply `SNOWFLAKE_PASSWORD`, a role-restricted `SNOWFLAKE_PAT` or a PEM `SNOWFLAKE_PRIVATE_KEY` through the environment. The test verifies session identity and reads the active role. Set `SNOWFLAKE_DATABASE` or `SNOWFLAKE_WAREHOUSE` to check an existing object's metadata and parameters too. Use exact names. No Kubernetes cluster or object changes are required.

## Prepare a warehouse lifecycle test

The end-to-end suite can create and remove objects, change privileges and consume credits. Reserve an isolated sandbox and a dedicated role.

Use the Go version in `go.mod`, Docker with enough resources for k3s, Helm, kubectl and just. Check the user’s effective privileges, inherited roles and secondary roles with the sandbox administrator. Grant only the operations needed for the selected tests. A role name alone cannot establish the scope of its privileges.

Use a secret manager to provide credentials to the test process. Keep private keys, passwords and cleanup files outside the repository.

| Environment variable | Required value |
| --- | --- |
| `SNOWPLANE_E2E_OPT_IN` | `isolated-sandbox` |
| `SNOWPLANE_E2E_ACCOUNT` | Independently approved organization and account name in `ORG-ACCOUNT` form |
| `SNOWPLANE_E2E_OWNER` | Person or team responsible for cleanup, using letters, digits, dots, underscores or hyphens |
| `SNOWPLANE_E2E_LEDGER` | Absolute path for a **new** file inside a private directory. Each attempt needs its own path. |
| `SNOWFLAKE_ACCOUNT` | Sandbox account identifier matching the approved account |
| `SNOWFLAKE_USER` | Dedicated uppercase user beginning with `SNOWPLANE_E2E_` |
| `SNOWFLAKE_ROLE` | Dedicated uppercase role beginning with `SNOWPLANE_E2E_`. Administrative roles and names containing `ADMIN` are refused. |
| `SNOWFLAKE_PRIVATE_KEY` or `SNOWFLAKE_PASSWORD` | Supply exactly one. Use the PEM key contents for key-pair authentication. |
| `SNOWFLAKE_WAREHOUSE` | Optional warehouse for operations that need compute |

The harness checks the active account, user and role, creates a private ledger and installs Snowplane in a disposable k3s cluster.

## GitHub Actions

The protected GitHub job runs only the warehouse smoke test on an approved tag with manual sandbox opt-in. Configure the `snowflake-sandbox` environment with variables `SANDBOX_ACCOUNT`, `SANDBOX_ROLE` and `SANDBOX_CLEANUP_OWNER` plus secrets `SNOWFLAKE_ACCOUNT`, `SNOWFLAKE_USER` and `SNOWFLAKE_PRIVATE_KEY`. Restrict access to the workflow and the ledger artifact.

## Run from the repository root

Check the guards and compile the suite offline first.

```sh
go test ./test/e2e/preflight
go test -tags e2e -c -o /tmp/snowplane-e2e.test ./test/e2e
```

With a reviewed sandbox, run the focused live exercise.

```sh
go test -tags e2e -run '^TestWarehouse_FullLifecycle$' -timeout 20m -count=1 ./test/e2e
```

`just test-e2e` exercises the full suite, including grants, policies and retained databases. It requires a broader sandbox scope. The separate `just e2e-setup-kind` recipe is for manual testing.

## Account for cleanup

Review the JSON Lines ledger after **every** run, especially after interruption. Compare each attempted effect with its recorded outcome and check unresolved objects individually in the approved sandbox. A removed Kubernetes resource or terminated cluster cannot establish deletion of a Snowflake object. Database and Schema resources are deliberately retained by the controller. The named owner must review those objects and record their disposition separately. Avoid wildcard cleanup. The GitHub job attempts to preserve its ledger for seven days. A runner lost before the upload may require checking the sandbox audit history directly.

A connection, this smoke test or a local mock cannot establish full pilot readiness. Keep evidence for each lifecycle operation, revision and account layout separate.
