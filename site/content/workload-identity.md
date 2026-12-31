+++
title = "Workload identity"
description = "Authenticate Snowplane with an OIDC ServiceAccount token. Configure Snowflake trust, token projection and a ProviderConfig."
weight = 50
[extra]
group = "Get started"
+++

Workload identity lets the operator authenticate with a short-lived identity token. The OIDC path uses a projected Kubernetes ServiceAccount token. The Snowflake service user must trust the matching issuer, subject and audience.

## Establish trust

Get the issuer from your cluster's OIDC configuration and verify that Snowflake can reach its discovery and signing endpoints. Check the deployed ServiceAccount name and namespace. Follow [Snowflake's provider-specific instructions](https://docs.snowflake.com/en/user-guide/workload-identity-federation) for prerequisites and supported combinations.

The following example assumes the default release name and a dedicated role. Replace the issuer and audience with your configured values before running it through an authorized Snowflake administrator.

```sql
CREATE USER SNOWPLANE_WIF_USER
  TYPE = SERVICE
  WORKLOAD_IDENTITY = (
    TYPE = OIDC
    ISSUER = 'https://issuer.example.org'
    SUBJECT = 'system:serviceaccount:snowplane-system:snowplane'
    OIDC_AUDIENCE_LIST = ('snowflake.example.org')
  );
GRANT ROLE SNOWPLANE_ROLE TO USER SNOWPLANE_WIF_USER;
```

## Project a token

Merge these settings into your [Helm values](@/helm-chart.md). Choose an audience dedicated to this integration and use the exact same value on the service user.

```yaml
workloadIdentity:
  enabled: true
  audience: snowflake.example.org
```

Copy [the OIDC provider sample](https://github.com/hupe1980/snowplane/blob/main/config/samples/providerconfig_wif.yaml). Set the account, user, role and warehouse. Keep `authenticationType: WorkloadIdentity` and the following provider settings.

```yaml
workloadIdentity:
  provider: OIDC
  tokenFilePath: /var/run/secrets/snowflake/token
```

The Helm setting controls the token audience. ProviderConfig tells the driver where to find the projected token. The driver reads it when opening a connection.

## Verify the connection

Check `kubectl describe providerconfig/default -n snowplane-system`. For a missing file, inspect the Deployment's projected volume and mount path. For a rejected token, compare issuer, audience and subject with the Snowflake user. Check token expiry and clock skew. Avoid printing tokens to logs.

For an installation that uses no Secrets, review the chart's Secret read and watch settings. A workload identity for the provider does not remove a typed resource's need to access its own credential references.
