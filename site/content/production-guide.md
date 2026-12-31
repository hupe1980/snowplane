+++
title = "Production guide"
description = "Review release settings, RBAC, network policies, sharding, recovery and rollout checks for Snowplane."
weight = 170
[extra]
group = "Operate"
+++

Assign one controller, provider identity and group of authorized users to each set of Snowflake objects before granting write access.

## Deployment checklist

- Build the operator and CRDs from the same revision. Pin the image digest, review the rendered [Helm chart](@/helm-chart.md) and test in a disposable account.
- Create a dedicated Snowflake service identity. Grant only the privileges needed by the enabled controllers. Review [Snowflake role setup](@/snowflake-role-setup.md) and prefer [workload identity](@/workload-identity.md) where supported.
- Restrict who can create and update Snowplane resources, credentials, controller workloads, admission policies and policy parameters. Verify the effective access of a representative user in each tenant namespace.
- Decide who can delete each object. The default retains the target. Inventory each explicit `Delete` and any historical default still stored on the object. Test the finalizer path as well as creation.
- Verify that a provider becomes Ready, that a small canary resource converges, and that alerts, backups and recovery work before onboarding more objects.

## What has been verified?

Check `support.json` and `snowplane.yaml` from the [same release](https://github.com/hupe1980/snowplane/releases). Each support row distinguishes verified schemas from live operations. Test unverified operations in your sandbox.

| Capability | Scope | Limit |
| --- | --- | --- |
| API shape | Generated CRDs, Helm copies and strict sample admission | Does not establish Snowflake privileges or SQL compatibility |
| Managed field comparison | Database, Schema, Warehouse, Streamlit | Read [field coverage](@/drift-detection.md) before relying on a match |
| Parent deletion | Database, Schema, SecondaryDatabase, SharedDatabase | Typed drop unsupported |
| Workload evidence | [DBTProject](@/dbt-projects.md) and [Streamlit](@/streamlit.md) | The controller cannot deploy dbt, activate Streamlit or certify a viewer. [Release checks](@/dbt-release.md) run separately. |
| Live lifecycle | Check each operation and the tested account layout in the candidate report | Connection success alone leaves lifecycle operations unverified |

Use an isolated account, a dedicated principal and an inventory of planned effects. Review [the live test prerequisites](https://github.com/hupe1980/snowplane/tree/main/test/e2e) before enabling any sandbox workflow. Check `pilotReady` before planning a pilot.

## Recommended Helm values

This example assumes two replicas in one release, a dedicated provider role and existing namespaces. Supply the actual image repository and digest when installing. Include the provider namespace and the namespaces of all referenced objects in `watchNamespaces`.

```yaml
replicaCount: 2
watchNamespaces: "snowplane-system,analytics"
leaderElection:
  enabled: true
controller:
  allowedRoles: "SNOWPLANE_ROLE"
  enableSQLStatement: false
networkPolicy:
  metricsNamespace: monitoring
rbac:
  secrets:
    write: false
  configMaps:
    write: false
```

The controller uses leader election for failover. Spread replicas across nodes and check that one can be drained without making the webhook unavailable. The default disruption budget allows one unavailable pod.

## Security Hardening

### RBAC

The chart binds its controller ClusterRole cluster-wide. That role can read Secrets, ConfigMaps and Namespace labels by default. `watchNamespaces` limits what the controller watches. Check its actual authorization separately.

```bash
identity=system:serviceaccount:snowplane-system:snowplane
kubectl auth can-i list secrets --all-namespaces --as="$identity"
kubectl auth can-i create secrets -n analytics --as="$identity"
kubectl auth can-i patch configmaps -n analytics --as="$identity"
```

For WIF-only installations without Secret references, disable `rbac.secrets.read`. This also turns off Secret watches and caching. An explicit Secret read still needs a `get` grant. Restart or reconfigure the controller when changing this mode.

The chart and standalone roles in `config/rbac/` use explicit bindings. For a standalone deployment, install the CRDs first and render `kubectl kustomize config/manager` with a pinned image override. That bundle includes the controller role, a namespaced Lease role and both bindings. Its service account is `snowplane-controller` in `snowplane-system`. The manifests omit [aggregation into Kubernetes built-in roles](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#aggregated-clusterroles). Check any other bindings your cluster grants.

| Role in the default Helm release | Access |
| --- | --- |
| `snowplane-viewer` | Read Snowplane resources and status. Status and SQL text can contain sensitive information. |
| `snowplane-editor` | Also manage most Snowflake objects, including users, grants and ownership. ProviderConfig, FieldExport and SQLStatement remain read-only. |
| `snowplane` | Controller service account permissions, including writes to status and finalizers. Reserve for the controller. |

Use namespaced RoleBindings and enumerate a smaller set of resource kinds for application teams. Access to grant management, programmable SQL bodies and Secret references warrants separate review. For a team that only needs database visibility, a narrow Role is sufficient.

```bash
kubectl create role database-reader -n analytics \
  --verb=get,list,watch --resource=databases.snowplane.hupe1980.github.io
kubectl create rolebinding database-readers -n analytics \
  --role=database-reader --group=analytics-readers
```

### FieldExport

By default the controller cannot write ConfigMaps or Secrets. Prefer a Role in the destination namespace over cluster-wide `rbac.configMaps.write` or `rbac.secrets.write`. To allow ConfigMap exports for the default Helm release in one namespace, grant the following access after reviewing all writers of FieldExport objects in that namespace.

```bash
kubectl create role snowplane-configmap-export -n analytics \
  --verb=create,patch,delete --resource=configmaps
kubectl create rolebinding snowplane-configmap-export -n analytics \
  --role=snowplane-configmap-export --serviceaccount=snowplane-system:snowplane
```

- A source and its destination share the FieldExport namespace. Use a dedicated target. The controller creates a missing target with the label `app.kubernetes.io/managed-by=snowplane-fieldexport`.
- To opt an existing target in, add that label yourself and choose a new key. The controller protects keys that already exist without a claim and keys claimed by another export. Keep the claim annotations intact.
- Removing an export releases its own key. Existing opted-in targets are retained. The controller deletes only a target it created, identified by `snowplane.hupe1980.github.io/fieldexport-created=true`, with no remaining data, owner references or other claims.
- Use a Secret for sensitive data. Limit both the readers of that Secret and the users who can create FieldExports. Keep write access in place until cleanup finishes.

### Write-only credentials

Use `passwordRef` for SecretWithBasicAuthentication, `secretStringRef` for SecretWithGenericString and `oauthRefreshTokenRef` for SecretWithAuthorizationCodeGrant. Each reference has a `name` and `key` in the same namespace. Keep credential material out of custom resources and Git.

```yaml
spec:
  secretStringRef:
    name: orders-app
    key: credential
```

Select one dedicated Secret per workload. Use a valid, nonempty UTF-8 value. The controller checks the Secret revision during reconciliation and resends write-only settings when its version or the managed spec changes. Replacing unrelated data in the same Secret can also trigger a write. Restrict permission to submit these resources as carefully as permission to use the credentials. A Secret reference is not proof of authorization by the caller.

### Role allowlist

Set `controller.allowedRoles` to the comma-separated Snowflake roles that the provider and `spec.useRole` may request. A configured allowlist requires an explicit provider role. Check the actual privileges and secondary roles available to that user in Snowflake. Keep administrators and unrelated grants off the service account.

### Resource Scoping

For a provider serving one team, start by adding the following fields to its spec. Use the actual database and schema names after Snowflake identifier resolution.

```yaml
spec:
  allowedNamespaces: [analytics]
  allowedRefNamespaces: [SAME]
  allowedDatabases: [ANALYTICS]
  allowedSchemas: [ANALYTICS.RAW, ANALYTICS.CURATED]
```

- A local provider needs no namespace lists. A remote Schema needs [explicit delegation](@/enterprise-multi-tenancy.md). Wildcards and namespace selectors cannot authorize remote use.
- `allowedRefNamespaces` defaults to local references. Name each permitted object namespace. Secret references must be local.
- Database and schema lists require exact, case-sensitive matches. Use the actual spelling of each quoted identifier. A schema name alone matches across databases. Use `DATABASE.SCHEMA` to qualify it. Entries with multiple dots are ambiguous and cannot match. Empty lists and the explicit entry `"*"` allow all. Prefix patterns such as `TEAM_*` do not match a family of names.
- These checks apply to resolved targets on supported resource kinds. Account-level privileges, object names in SQL bodies and arbitrary SQL require Snowflake authorization controls.

### NetworkPolicy

The default chart permits DNS to `kube-system` and TCP ports 443 and 6443 to any destination. It allows metrics and health checks from any source unless `networkPolicy.metricsNamespace` is set. The optional webhook permits ingress to its serving port.

Verify [NetworkPolicy enforcement](https://kubernetes.io/docs/concepts/services-networking/network-policies/) with your cluster networking implementation. Before narrowing `networkPolicy.egressCIDRs`, include the Kubernetes API endpoint and all required Snowflake destinations. Check DNS, certificate validation, cloud identity and telemetry separately. Add only the needed exceptions with `extraEgress` or `extraIngress`. Test after DNS or endpoint changes.

### Ownership webhook

Enable `webhook.enabled` to check for conflicting ownership during admission. Scope `webhook.namespaceSelector` to the watched namespaces. The [webhook configuration](@/helm-chart.md#webhook) defaults to `Ignore` if the API server cannot reach the webhook. Exercise certificate rotation and an unavailable backend before choosing `Fail`. Keep a single owner for each external object across clusters.

### OPA/Gatekeeper role restriction

Use [Gatekeeper constraints](https://open-policy-agent.github.io/gatekeeper/website/docs/howto/) to validate ProviderConfig `spec.role` and resource `spec.useRole` against the controller allowlist. Test both creation and updates as a tenant.

## SQLStatement Security

Leave `controller.enableSQLStatement` off unless a typed resource cannot express the operation. Anyone able to change a SQLStatement can exercise the provider user's SQL privileges. Review existing objects across the cluster **before** enabling reconciliation.

### Namespace restriction

For Kubernetes 1.30 and later, the repository provides a [ValidatingAdmissionPolicy](https://kubernetes.io/docs/reference/access-authn-authz/validating-admission-policy/). Edit the allowlist ConfigMap first. Its default namespace is `snowplane-system` and its sample entries are `data-eng,platform-team`. Update the binding too if you move it.

```bash
kubectl apply -f config/admission/sqlstatement-namespace-allowlist-sample.yaml
kubectl apply -f config/admission/sqlstatement-namespace-restriction.yaml
kubectl get sqlstatements.snowplane.hupe1980.github.io --all-namespaces
```

Grant callers read access to that specific parameter ConfigMap. Restrict updates to trusted policy administrators. Test with actual user credentials using `kubectl apply --dry-run=server` in both an allowed namespace and a denied namespace. A lack of permission to create the resource can mask whether admission is working.

The policy covers new SQLStatements and spec changes. It permits metadata-only updates so existing objects can finalize. Removing a namespace leaves existing objects, running SQL and deletion behavior in place. Review them separately. Missing parameters cause matching requests to be denied.

### RBAC and SQL controls

Grant SQLStatement access through a separate namespaced Role and RoleBinding. Restrict deletion as well as creation because deletion can trigger `spec.revert`. Use a dedicated low-privilege provider for these operations.

```yaml
controller:
  enableSQLStatement: true
  sqlStatementDenylist: "DROP DATABASE,DROP SCHEMA,ALTER USER,DROP USER"
```

The denylist checks SQL keyword patterns for execute, observe and revert. Treat it as an additional guard. Users providing SQL must be trusted with the underlying role. Review statements marked `dangerousAllowDestructive`. Verify the result in Snowflake before retrying an ambiguous operation. Each field accepts one statement. The execute and revert SQL are immutable.

## Observability

[Monitor provider health, reconciliation errors and rate limits](@/observability.md). Check each condition’s observed generation against the current spec. A healthy pod can serve other teams while a provider is offline.

## Scaling

### Horizontal Scaling

Measure controller queues, Snowflake operation latency and rate-limit waits first. Increasing `replicaCount` adds failover capacity. To run more than one active reconciler group, deploy one Helm release per shard. The following example assumes a new installation with a common `values.yaml`, a pinned image and no conflicting release or `fullnameOverride`.

```bash
for shard in 0 1 2; do
  helm upgrade --install "snowplane-$shard" charts/snowplane \
    -n snowplane-system --create-namespace -f values.yaml \
    --set sharding.enabled=true \
    --set sharding.shardCount=3 \
    --set sharding.shardID="$shard" --wait
done
```

Keep the shard count, namespace set and controller flags identical. Each release needs a distinct ID from zero to one less than the count. Leader election IDs receive a shard suffix automatically. The owner shard updates provider health. Other shards still receive credential invalidations and dependency notifications.

Changing the count changes ownership. Stop the previous set before starting a new topology and allow active operations to finish. Check all shard leaders and resource convergence after the change. Plan for the resulting reconciliation pause. For independent releases use distinct leader election IDs and disjoint resource scopes.

### Rate limiting

Rate limits count reconciliations reaching provider resolution. One pass can issue several statements. `rateLimit.qps` limits each controller and provider pair. `rateLimit.accountQps` bounds the aggregate for a provider in one process. Multiple ProviderConfigs for one account, shards and clusters can each contribute traffic. Budget for their combined load and for restarts. Adjust one setting at a time and monitor throttling before increasing concurrency.

## Multi-cluster deployments

Partition external objects and Snowflake grants across clusters. A webhook or controller checking one Kubernetes API cannot establish ownership in a different cluster. Maintain an inventory of which account, database, schema and object each cluster manages. Before switching owners, stop the old writer and verify the external state.

## Upgrade procedure

Review schema and policy changes, apply CRDs before upgrading the controller and verify representative resources after rollout. Follow the [Helm upgrade instructions](@/helm-chart.md#upgrade). A controller rollback cannot undo SQL already executed.

## Disaster Recovery

1. Preserve reviewed resource specs, provider settings, identity configuration and policy manifests. Keep encrypted credentials in a separate recovery system. Record the deployed image digest and CRD revision.
2. Quiesce previous writers. Inventory surviving Snowflake objects, grants, ownership and any interrupted create, delete or SQL operations. Consult Snowflake query history when an outcome is uncertain.
3. Restore matching CRDs, RBAC, policies and credentials. Check provider health before restoring dependent resources. Rebuild manifests from desired state without stale status, UIDs, resource versions, finalizers or export claims.
4. For existing objects, start with `spec.managementPolicies.observeOnly: true` and `spec.deletionPolicy: Orphan` where supported. Confirm identity, owner and resolved dependencies. Review the intended changes before explicit adoption. `createOrAlter` defaults to false and requires deliberate opt-in.
5. Restore parents first. Verify status and grants before restoring dependent resources or exports. Recreate SQLStatements only after confirming that execution or reversion will be safe. Do not remove finalizers to force recovery without first accounting for the external state.
