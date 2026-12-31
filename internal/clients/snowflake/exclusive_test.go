package snowflake

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	gosnowflake "github.com/snowflakedb/gosnowflake/v2"
	"github.com/stretchr/testify/require"
)

// An unbound resource must lose a creation race, even when its eventual
// management policy allows full definitions. Exercise the real SQL and
// duplicate error mapping. The generic controller tests policy suppression.
func checkExclusive[O any, C interface {
	Create(context.Context, O) error
}](t *testing.T, kind, objectType string, client func(SQLExecutor) C, opts O) {
	t.Helper()
	t.Run(kind, func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		// Require a quoted identifier immediately after the object type. Neither
		// OR REPLACE, OR ALTER nor IF NOT EXISTS may absorb the conflict.
		mock.ExpectExec(`^CREATE ` + objectType + ` "`).WillReturnError(&gosnowflake.SnowflakeError{Number: ErrCodeObjectAlreadyExists, Message: "driver-canary"})
		err = client(&Client{db: db}).Create(t.Context(), opts)
		require.ErrorIs(t, err, ErrObjectAlreadyExists)
		if objectType == "SECRET" {
			require.NotContains(t, err.Error(), "driver-canary")
			var driver *gosnowflake.SnowflakeError
			require.NotErrorAs(t, err, &driver)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestExclusiveCreation(t *testing.T) {
	t.Parallel()
	account := NewAccountObjectIdentifier("OBJ")
	database := NewDatabaseObjectIdentifier("DB", "OBJ")
	schema := NewSchemaObjectIdentifier("DB", "S", "OBJ")
	checkExclusive(t, "APIAuthenticationIntegrationWithAuthorizationCodeGrant", "SECURITY INTEGRATION", NewAPIAuthenticationIntegrationClient, CreateAPIAuthenticationIntegrationOptions{
		Name: account, OAuthGrantType: OAuthGrantTypeAuthorizationCode, OAuthClientID: "example", OAuthClientSecret: "fixture",
	})
	checkExclusive(t, "APIAuthenticationIntegrationWithClientCredentials", "SECURITY INTEGRATION", NewAPIAuthenticationIntegrationClient, CreateAPIAuthenticationIntegrationOptions{
		Name: account, OAuthGrantType: OAuthGrantTypeClientCredentials, OAuthClientID: "example", OAuthClientSecret: "fixture",
	})
	checkExclusive(t, "APIAuthenticationIntegrationWithJWTBearer", "SECURITY INTEGRATION", NewAPIAuthenticationIntegrationClient, CreateAPIAuthenticationIntegrationOptions{
		Name: account, OAuthGrantType: OAuthGrantTypeJWTBearer, OAuthClientID: "example", OAuthClientSecret: "fixture", OAuthAssertionIssuer: new("issuer"),
	})
	checkExclusive(t, "APIIntegration", "API INTEGRATION", NewAPIIntegrationClient, CreateAPIIntegrationOptions{
		Name: account, APIProvider: "aws_api_gateway", APIAllowedPrefixes: []string{"https://example.org/"}, APIAWSRoleARN: new("arn:aws:iam::123456789012:role/A"),
	})
	checkExclusive(t, "AccountRole", "ROLE", NewAccountRoleClient, CreateAccountRoleOptions{Name: account})
	checkExclusive(t, "Alert", "ALERT", NewAlertClient, CreateAlertOptions{Name: schema, Condition: "SELECT 1", Action: "SELECT 2"})
	checkExclusive(t, "AuthenticationPolicy", "AUTHENTICATION POLICY", NewAuthenticationPolicyClient, CreateAuthenticationPolicyOptions{Name: schema})
	checkExclusive(t, "ComputePool", "COMPUTE POOL", NewComputePoolClient, CreateComputePoolOptions{
		Name: account, MinNodes: 1, MaxNodes: 1, InstanceFamily: "CPU_X64_XS",
	})
	checkExclusive(t, "CortexSearchService", "CORTEX SEARCH SERVICE", NewCortexSearchServiceClient, CreateCortexSearchServiceOptions{
		Name: schema, On: "TITLE", Warehouse: "WH", TargetLag: "1 minute", Query: "SELECT TITLE FROM T",
	})
	checkExclusive(t, "Database", "DATABASE", NewDatabaseClient, CreateDatabaseOptions{Name: account})
	checkExclusive(t, "DatabaseRole", "DATABASE ROLE", NewDatabaseRoleClient, CreateDatabaseRoleOptions{Name: database})
	checkExclusive(t, "DynamicTable", "DYNAMIC TABLE", NewDynamicTableClient, CreateDynamicTableOptions{
		Name: schema, Query: "SELECT A FROM T", TargetLag: "1 minute", Warehouse: "WH",
	})
	checkExclusive(t, "EmailNotificationIntegration", "NOTIFICATION INTEGRATION", NewEmailNotificationIntegrationClient, CreateEmailNotificationIntegrationOptions{Name: account, AllowedRecipients: []string{"demo@example.org"}})
	checkExclusive(t, "ExternalFunction", "EXTERNAL FUNCTION", NewExternalFunctionClient, CreateExternalFunctionOptions{
		Name: schema, APIIntegration: "API", ReturnType: "NUMBER", URL: "https://example.org/",
	})
	checkExclusive(t, "ExternalOAuthIntegration", "SECURITY INTEGRATION", NewExternalOAuthIntegrationClient, CreateExternalOAuthIntegrationOptions{
		Name: account, ExternalOAuthType: "CUSTOM", Issuer: "https://example.org/", TokenUserMappingClaim: "sub", SnowflakeUserMappingAttribute: "LOGIN_NAME",
	})
	checkExclusive(t, "ExternalStage", "STAGE", NewExternalStageClient, CreateExternalStageOptions{Name: schema, URL: "s3://bucket/"})
	checkExclusive(t, "ExternalTable", "EXTERNAL TABLE", NewExternalTableClient, CreateExternalTableOptions{
		Name: schema, Location: "@DB.S.STAGE", FileFormat: "TYPE = PARQUET",
	})
	checkExclusive(t, "ExternalVolume", "EXTERNAL VOLUME", NewExternalVolumeClient, CreateExternalVolumeOptions{
		Name: account, StorageLocations: []ExternalVolumeStorageLocationOption{{Name: "L", StorageProvider: "GCS", StorageBaseURL: "gcs://bucket/"}},
	})
	checkExclusive(t, "FailoverGroup", "FAILOVER GROUP", NewFailoverGroupClient, CreateFailoverGroupOptions{
		Name: account, ObjectTypes: []string{"DATABASES"}, AllowedAccounts: []string{"ORG.ACC"},
	})
	checkExclusive(t, "FileFormat", "FILE FORMAT", NewFileFormatClient, CreateFileFormatOptions{Name: schema, Type: "CSV"})
	checkExclusive(t, "FunctionJava", "FUNCTION", NewFunctionClient, CreateFunctionOptions{Name: schema, Returns: "NUMBER", Language: "JAVA"})
	checkExclusive(t, "FunctionJavascript", "FUNCTION", NewFunctionClient, CreateFunctionOptions{Name: schema, Returns: "NUMBER", Language: "JAVASCRIPT"})
	checkExclusive(t, "FunctionPython", "FUNCTION", NewFunctionClient, CreateFunctionOptions{Name: schema, Returns: "NUMBER", Language: "PYTHON"})
	checkExclusive(t, "FunctionSQL", "FUNCTION", NewFunctionClient, CreateFunctionOptions{Name: schema, Returns: "NUMBER", Language: "SQL"})
	checkExclusive(t, "FunctionScala", "FUNCTION", NewFunctionClient, CreateFunctionOptions{Name: schema, Returns: "NUMBER", Language: "SCALA"})
	checkExclusive(t, "GitRepository", "GIT REPOSITORY", NewGitRepositoryClient, CreateGitRepositoryOptions{
		Name: schema, Origin: "https://example.org/repo", APIIntegration: "API",
	})
	checkExclusive(t, "ImageRepository", "IMAGE REPOSITORY", NewImageRepositoryClient, CreateImageRepositoryOptions{Name: schema})
	checkExclusive(t, "InternalStage", "STAGE", NewInternalStageClient, CreateInternalStageOptions{Name: schema})
	checkExclusive(t, "MaskingPolicy", "MASKING POLICY", NewMaskingPolicyClient, CreateMaskingPolicyOptions{
		Name: schema, Signature: []MaskingPolicyArgument{{Name: "A", Type: "NUMBER"}}, Body: "A",
	})
	checkExclusive(t, "MaterializedView", "MATERIALIZED VIEW", NewMaterializedViewClient, CreateMaterializedViewOptions{Name: schema, Statement: "SELECT A FROM T"})
	checkExclusive(t, "NetworkPolicy", "NETWORK POLICY", NewNetworkPolicyClient, CreateNetworkPolicyOptions{Name: account})
	checkExclusive(t, "NetworkRule", "NETWORK RULE", NewNetworkRuleClient, CreateNetworkRuleOptions{
		Name: schema, Mode: "INGRESS", Type: "IPV4", ValueList: []string{"192.0.2.1"},
	})
	checkExclusive(t, "OAuthIntegrationForCustomClients", "SECURITY INTEGRATION", NewOAuthIntegrationForCustomClientsClient, CreateOAuthIntegrationForCustomClientsOptions{
		Name: account, OAuthClientType: "CONFIDENTIAL", OAuthRedirectURI: "https://example.org/",
	})
	checkExclusive(t, "OAuthIntegrationForPartnerApplications", "SECURITY INTEGRATION", NewOAuthIntegrationForPartnerApplicationsClient, CreateOAuthIntegrationForPartnerApplicationsOptions{Name: account, OAuthClient: "TABLEAU_DESKTOP"})
	checkExclusive(t, "PasswordPolicy", "PASSWORD POLICY", NewPasswordPolicyClient, CreatePasswordPolicyOptions{Name: schema})
	checkExclusive(t, "Pipe", "PIPE", NewPipeClient, CreatePipeOptions{Name: schema, CopyStatement: "COPY INTO T FROM @STAGE"})
	checkExclusive(t, "PrimaryConnection", "CONNECTION", NewPrimaryConnectionClient, CreatePrimaryConnectionOptions{Name: account})
	checkExclusive(t, "ProcedureJava", "PROCEDURE", NewProcedureClient, CreateProcedureOptions{Name: schema, Returns: "NUMBER", Language: "JAVA"})
	checkExclusive(t, "ProcedureJavascript", "PROCEDURE", NewProcedureClient, CreateProcedureOptions{Name: schema, Returns: "NUMBER", Language: "JAVASCRIPT"})
	checkExclusive(t, "ProcedurePython", "PROCEDURE", NewProcedureClient, CreateProcedureOptions{Name: schema, Returns: "NUMBER", Language: "PYTHON"})
	checkExclusive(t, "ProcedureSQL", "PROCEDURE", NewProcedureClient, CreateProcedureOptions{Name: schema, Returns: "NUMBER", Language: "SQL"})
	checkExclusive(t, "ProcedureScala", "PROCEDURE", NewProcedureClient, CreateProcedureOptions{Name: schema, Returns: "NUMBER", Language: "SCALA"})
	checkExclusive(t, "QueueNotificationIntegration", "NOTIFICATION INTEGRATION", NewQueueNotificationIntegrationClient, CreateQueueNotificationIntegrationOptions{
		Name: account, NotificationProvider: "AWS_SNS", Direction: "OUTBOUND",
	})
	checkExclusive(t, "ResourceMonitor", "RESOURCE MONITOR", NewResourceMonitorClient, CreateResourceMonitorOptions{Name: account})
	checkExclusive(t, "RowAccessPolicy", "ROW ACCESS POLICY", NewRowAccessPolicyClient, CreateRowAccessPolicyOptions{
		Name: schema, Signature: []RowAccessPolicyArgument{{Name: "A", Type: "NUMBER"}}, Body: "A > 0",
	})
	checkExclusive(t, "SAML2Integration", "SECURITY INTEGRATION", NewSAML2IntegrationClient, CreateSAML2IntegrationOptions{
		Name: account, Issuer: "issuer", SSOURL: "https://example.org/", Provider: "CUSTOM", X509Cert: "fixture",
	})
	checkExclusive(t, "SCIMIntegration", "SECURITY INTEGRATION", NewSCIMIntegrationClient, CreateSCIMIntegrationOptions{
		Name: account, SCIMClient: "GENERIC", RunAsRole: "GENERIC_SCIM_PROVISIONER",
	})
	checkExclusive(t, "Schema", "SCHEMA", NewSchemaClient, CreateSchemaOptions{Name: database})
	checkExclusive(t, "SecondaryConnection", "CONNECTION", NewSecondaryConnectionClient, CreateSecondaryConnectionOptions{Name: account, AsReplicaOf: "ORG.ACC.C"})
	checkExclusive(t, "SecondaryDatabase", "DATABASE", NewSecondaryDatabaseClient, CreateSecondaryDatabaseOptions{Name: account, AsReplicaOf: "ORG.ACC.D"})
	checkExclusive(t, "SecretWithAuthorizationCodeGrant", "SECRET", NewSecretClient, CreateSecretOptions{
		Name: schema, SecretType: SecretTypeOAuth2, APIAuthentication: "AUTH", OAuthRefreshToken: "fixture",
	})
	checkExclusive(t, "SecretWithBasicAuthentication", "SECRET", NewSecretClient, CreateSecretOptions{
		Name: schema, SecretType: SecretTypePassword, Username: "user", Password: "fixture",
	})
	checkExclusive(t, "SecretWithClientCredentials", "SECRET", NewSecretClient, CreateSecretOptions{
		Name: schema, SecretType: SecretTypeOAuth2, APIAuthentication: "AUTH",
	})
	checkExclusive(t, "SecretWithGenericString", "SECRET", NewSecretClient, CreateSecretOptions{
		Name: schema, SecretType: SecretTypeGenericString, SecretString: "fixture",
	})
	checkExclusive(t, "Sequence", "SEQUENCE", NewSequenceClient, CreateSequenceOptions{Name: schema})
	checkExclusive(t, "Service", "SERVICE", NewServiceClient, CreateServiceOptions{Name: schema, ComputePool: "POOL", Specification: new("spec: {}")})
	checkExclusive(t, "Share", "SHARE", NewShareClient, CreateShareOptions{Name: account})
	checkExclusive(t, "SharedDatabase", "DATABASE", NewSharedDatabaseClient, CreateSharedDatabaseOptions{Name: account, FromShare: "ORG.ACC.SH"})
	checkExclusive(t, "StorageIntegrationAWS", "STORAGE INTEGRATION", NewStorageIntegrationAWSClient, CreateStorageIntegrationAWSOptions{
		Name: account, StorageAllowedLocations: []string{"s3://bucket/"}, StorageAWSRoleARN: "arn:aws:iam::123456789012:role/A",
	})
	checkExclusive(t, "StorageIntegrationAzure", "STORAGE INTEGRATION", NewStorageIntegrationAzureClient, CreateStorageIntegrationAzureOptions{
		Name: account, StorageAllowedLocations: []string{"azure://bucket/"}, AzureTenantID: "tenant",
	})
	checkExclusive(t, "StorageIntegrationGCS", "STORAGE INTEGRATION", NewStorageIntegrationGCSClient, CreateStorageIntegrationGCSOptions{
		Name: account, StorageAllowedLocations: []string{"gcs://bucket/"},
	})
	checkExclusive(t, "StreamOnDirectoryTable", "STREAM", NewStreamClient, CreateStreamOptions{
		Name: schema, SourceType: StreamSourceStage, SourceName: `"DB"."S"."T"`,
	})
	checkExclusive(t, "StreamOnDynamicTable", "STREAM", NewStreamClient, CreateStreamOptions{
		Name: schema, SourceType: StreamSourceDynamicTable, SourceName: `"DB"."S"."T"`,
	})
	checkExclusive(t, "StreamOnExternalTable", "STREAM", NewStreamClient, CreateStreamOptions{
		Name: schema, SourceType: StreamSourceExternalTable, SourceName: `"DB"."S"."T"`,
	})
	checkExclusive(t, "StreamOnTable", "STREAM", NewStreamClient, CreateStreamOptions{
		Name: schema, SourceType: StreamSourceTable, SourceName: `"DB"."S"."T"`,
	})
	checkExclusive(t, "StreamOnView", "STREAM", NewStreamClient, CreateStreamOptions{
		Name: schema, SourceType: StreamSourceView, SourceName: `"DB"."S"."T"`,
	})
	checkExclusive(t, "Streamlit", "STREAMLIT", NewStreamlitClient, CreateStreamlitOptions{Name: schema})
	checkExclusive(t, "Table", "TABLE", NewTableClient, CreateTableOptions{
		Name: schema, Columns: []CreateTableColumn{{Name: "A", Type: "NUMBER"}},
	})
	checkExclusive(t, "Tag", "TAG", NewTagClient, CreateTagOptions{Name: schema})
	checkExclusive(t, "Task", "TASK", NewTaskClient, CreateTaskOptions{Name: schema, SQLStatement: "SELECT 1"})
	checkExclusive(t, "User", "USER", NewUserClient, CreateUserOptions{Name: account})
	checkExclusive(t, "View", "VIEW", NewViewClient, CreateViewOptions{Name: schema, Statement: "SELECT 1"})
	checkExclusive(t, "Warehouse", "WAREHOUSE", NewWarehouseClient, CreateWarehouseOptions{Name: account})
	checkExclusive(t, "WebhookNotificationIntegration", "NOTIFICATION INTEGRATION", NewWebhookNotificationIntegrationClient, CreateWebhookNotificationIntegrationOptions{Name: account, WebhookURL: "https://example.org/"})
}
