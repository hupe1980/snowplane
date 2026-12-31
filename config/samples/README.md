# Snowplane samples

Choose individual files. **Do not apply this directory recursively.** The credentials are alternatives for the same provider. Some examples grant account privileges, transfer ownership, run destructive SQL, or create billable resources. Explicit `Delete` can drop the corresponding object. The default retains it. Database and schema containers always remain in Snowflake.

## Choose a template

All 89 kinds have a manifest. Templates marked `paused: true` exercise schema validation without running Snowflake SQL. Replace example identifiers, cloud endpoints, handler packages and role assignments before enabling one. Check runtime availability and account privileges independently. Material for `orders-app` must be provisioned as a dedicated Kubernetes Secret in the workload namespace. Never place its credential in these files.

- [Read an existing database](database_observe_only.yaml) or [adopt it](database_adopt.yaml).
- [Inspect a dbt project](dbtproject_basic.yaml) and [check a proposed revision](../../site/content/dbt-projects.md#check-a-proposed-revision) against an [example approval](../../hack/dbt-approval.example.json).
- [Inspect a Streamlit app](streamlit_basic.yaml).
- [Inspect a sandbox preview](streamlit-preview/review.yaml) with a dedicated provider. The optional [namespace policy](../admission/streamlit-preview.yaml) limits submitted Streamlit resources to one read-only app. Follow the [setup instructions](../../site/content/streamlit.md#restrict-preview-inspection) and [check independent viewer evidence](../../site/content/streamlit.md#check-viewer-evidence-in-ci).
- [Start a paused Python function](functionpython_basic.yaml), [reference a Secret](secretwithgenericstring_basic.yaml) or [review role assignment](accountroleassignment_basic.yaml).

For one team, [start with a local provider and paused targets](local-team.yaml). See the [namespace setup](../../site/content/getting-started.md) before applying it.

For platform and feature teams, [delegate one paused Schema](delegated-team.yaml). Start with a Ready `platform/product` Database. Supply a separate provider key in `platform` and [pin the actual identities](../../site/content/enterprise-multi-tenancy.md) before applying. Install the [field policy](../admission/orders-schema-author.yaml) before the [author role](../rbac/orders-example.yaml). The platform unpauses the Schema after checking access.

For promotion, repeat enrollment with the destination UIDs, account identity and credentials. Copy only the reviewed intent. To revoke access, remove the delegation, withdraw the role's Snowflake privileges and inspect outstanding work. Retain the Schema while assigning its next owner.

## Start with a sandbox

Install [the controller and CRDs](../../site/content/helm-chart.md), then pick one ProviderConfig. The local team example uses `orders-test` and `orders-local`. Most examples use `snowplane-system` and `providerRef.name: default`. The Streamlit review uses the `preview` namespace and provider. If you change namespaces, update `metadata.namespace`, `spec.allowedNamespaces` and any namespaced credentials together. Ensure the controller watches the namespace.

| Authentication | Sample | Prerequisite |
| --- | --- | --- |
| RSA key | [Key pair](providerconfig_keypair.yaml) | A Secret named `snowflake-credentials` with a PEM `privateKey` |
| OIDC | [Workload identity](providerconfig_wif.yaml) | Snowflake trusts the controller identity and the projected token audience |
| Password | [Username and password](providerconfig_password.yaml) | The same Secret name with a `password` key and an account that permits this authentication method |

For a key pair, put the public key on the Snowflake user. Keep private keys out of Git. Replace the account, user, role and warehouse in a copy of the manifest. The role needs privileges for the operations you choose.

```bash
kubectl create secret generic snowflake-credentials -n snowplane-system \
  --from-file=privateKey=./rsa_key.p8
kubectl apply -f ./my-providerconfig.yaml
kubectl wait -n snowplane-system --for=condition=Ready providerconfig/default --timeout=2m
```

Run these commands from the repository root to check the example manifests against your installed API. Server-side dry runs do not contact Snowflake.

```bash
kubectl apply --dry-run=server --validate=strict \
  -f config/samples/database_basic.yaml \
  -f config/samples/schema_basic.yaml \
  -f config/samples/table_basic.yaml
```

When you are ready to create `MY_DATABASE.MY_SCHEMA.EVENTS`, apply those files without `--dry-run=server`. Follow progress with `kubectl describe table/my-table -n snowplane-system`. For cleanup, remove dependents before their parents and leave the provider and controller running until finalizers finish.

## Related examples

- [Detect-only drift](warehouse_detect_only.yaml) reports external edits and still applies changes from your spec.
- [Database with schemas](database_with_schemas.yaml) creates the parents for [the full table](table_full.yaml) and [the secure view](view_secure.yaml). Check edition requirements, roles and grants before applying.
- [ConfigMap export](fieldexport_configmap.yaml) reads [the full database](database_full.yaml). [Secret export](fieldexport_secret.yaml) reads [the full user](user_full.yaml). Grant the controller write access only in the target namespace. Use a fresh target and key.
- SQL snippets may depend on pre-existing tables, procedures, integrations or users. Prefer a typed resource whenever one exists. Review the [SQLStatement controls](../../site/content/production-guide.md#sqlstatement-security) before opting in.
- Quote the key `"on"` in YAML grant manifests. Kubernetes YAML parsers may read an unquoted `on` as a boolean.

Contributors can run `just test-integration` to submit every manifest to a local Kubernetes API server with strict validation and check the defaulted specs against the controller validators. For offline runs, set `KUBEBUILDER_ASSETS` to an existing Kubernetes 1.35 envtest directory. This test does not execute Snowflake SQL.
