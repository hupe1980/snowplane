+++
title = "Install Snowplane"
description = "Install Snowplane with Helm, connect a Snowflake service user and observe a database before creating resources."
weight = 20
[extra]
group = "Get started"
+++

Install the operator with Helm and inspect an existing database in a sandbox account. Only the optional creation step writes to Snowflake.

## Install from a checkout

Use a local kind cluster named `kind` with Docker, just, kubectl and Helm. Verify the Kubernetes context first. For other clusters see [Helm installation](@/helm-chart.md).

```sh
git clone https://github.com/hupe1980/snowplane.git
cd snowplane
kubectl config current-context
just docker-build
kind load docker-image ghcr.io/hupe1980/snowplane:dev
helm upgrade --install snowplane charts/snowplane \
  -n snowplane-system --create-namespace --wait --timeout 5m \
  --set image.tag=dev --set watchNamespaces=snowplane-system
kubectl rollout status deployment/snowplane -n snowplane-system
```

## Connect to Snowflake

Use a dedicated Snowflake service user and [role](@/snowflake-role-setup.md) with visibility into the database. Register the public key for the user. For this example use a PEM private key stored outside the repository. See [workload identity](@/workload-identity.md) for a passwordless alternative without a private key Secret.

```sh
kubectl create secret generic snowflake-credentials -n snowplane-system \
  --from-file=privateKey="$HOME/.snowflake/rsa_key.p8"
cp config/samples/providerconfig_keypair.yaml /tmp/snowplane-provider.yaml
```

Edit the copy to set the account identifier, user, role and warehouse. Keep the provider name `default`. The user must have the role, and the role must be able to use the selected warehouse. For an encrypted key, add the passphrase to the same Secret and set `spec.credentials.passphraseKey` to its key name.

```sh
kubectl apply --validate=strict -f /tmp/snowplane-provider.yaml
kubectl wait -n snowplane-system --for=condition=Ready providerconfig/default --timeout=2m
```

If the wait times out, run `kubectl describe providerconfig/default -n snowplane-system`. Check the Secret key name, account, role and namespace restrictions before continuing.

## Read the database

Copy `config/samples/database_observe_only.yaml` and set `spec.name` to the exact Snowflake identifier. Here the database is named `INVENTORY`.

```yaml
apiVersion: snowplane.hupe1980.github.io/v1alpha1
kind: Database
metadata:
  name: observed-database
  namespace: snowplane-system
spec:
  name: INVENTORY
  providerRef:
    name: default
  managementPolicies:
    observeOnly: true
  deletionPolicy: Orphan
```

Save the manifest as `/tmp/observe.yaml` and check it against the installed API.

```sh
kubectl apply --dry-run=server --validate=strict -f /tmp/observe.yaml
kubectl apply -f /tmp/observe.yaml
kubectl wait -n snowplane-system --for=condition=Ready database/observed-database --timeout=2m
kubectl describe database/observed-database -n snowplane-system
```

Inspect the conditions and fully qualified name. A missing or invisible database stays unready. Observation creates no ownership binding. Deleting this example leaves the database in place.

```sh
kubectl delete -f /tmp/observe.yaml
```

## Optionally manage a new database

Check that `MY_DATABASE` is unused and that the sandbox role has the required privileges. Apply only the examples you intend to run. Some samples change account privileges or consume credits.

```sh
kubectl apply -f config/samples/database_basic.yaml
kubectl wait -n snowplane-system --for=condition=Ready database/my-database --timeout=2m
kubectl get database/my-database -n snowplane-system -o jsonpath='{.status.binding}'
```

A managed object should have phase `Managed`. For an existing target, review [adoption and deletion policies](@/annotations.md) before opting into management.

Verify the retention policy and remove the example from Kubernetes.

```sh
kubectl get database/my-database -n snowplane-system -o jsonpath='{.spec.deletionPolicy}'
kubectl delete database/my-database -n snowplane-system
```

The database remains in Snowflake and may incur charges. Have its owner review dependents, data and grants before manual cleanup. For other kinds, [choose a deletion policy](@/annotations.md) before enabling GitOps pruning.

## Start with a team namespace

For an isolated team, use the [local example](https://github.com/hupe1980/snowplane/blob/main/config/samples/local-team.yaml). Add `orders-test` to `watchNamespaces`, create that namespace and supply `orders-credentials` with the `privateKey` key there. Set the account, user and role. Keep both targets paused until the provider is Ready and its account and region match. Review and unpause `PRODUCT` before `ORDERS`.

For named read access, bind the [reviewer Role](https://github.com/hupe1980/snowplane/blob/main/config/rbac/local-review-example.yaml) to a separate delivery identity. See [team access](@/enterprise-multi-tenancy.md) for delegated providers.
