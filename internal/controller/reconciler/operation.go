package reconciler

import api "github.com/hupe1980/snowplane/api/v1alpha1"

type operationClass uint8

const (
	unknownOperation operationClass = iota
	namedOperation
	parentOperation
	relationshipOperation
	statementOperation
	observationOnly
)

// Keep new kinds read-blocked until their acquisition and cleanup semantics
// are reviewed. The scheme coverage test detects omissions at build time.
func operationFor(obj ManagedResource) operationClass {
	switch obj.(type) {
	case *api.Database, *api.Schema, *api.SharedDatabase,
		*api.SecondaryDatabase:
		return parentOperation
	case *api.GrantPrivilegesToAccountRole, *api.GrantPrivilegesToDatabaseRole, *api.GrantPrivilegesToShare,
		*api.GrantOwnership, *api.AccountRoleAssignment, *api.DatabaseRoleAssignment,
		*api.TagAssociation, *api.NetworkPolicyAttachment, *api.PasswordPolicyAttachment,
		*api.MaskingPolicyApplication, *api.TableConstraint:
		return relationshipOperation
	case *api.SQLStatement:
		return statementOperation
	case *api.DBTProject:
		return observationOnly
	case *api.APIAuthenticationIntegrationWithAuthorizationCodeGrant, *api.APIAuthenticationIntegrationWithClientCredentials, *api.APIAuthenticationIntegrationWithJWTBearer,
		*api.APIIntegration, *api.AccountRole, *api.Alert,
		*api.AuthenticationPolicy, *api.ComputePool, *api.CortexSearchService,
		*api.DatabaseRole, *api.DynamicTable, *api.EmailNotificationIntegration,
		*api.ExternalFunction, *api.ExternalOAuthIntegration, *api.ExternalStage,
		*api.ExternalTable, *api.ExternalVolume, *api.FailoverGroup,
		*api.FileFormat, *api.FunctionJava, *api.FunctionJavascript,
		*api.FunctionPython, *api.FunctionSQL, *api.FunctionScala,
		*api.GitRepository, *api.ImageRepository, *api.InternalStage,
		*api.MaskingPolicy, *api.MaterializedView, *api.NetworkPolicy,
		*api.NetworkRule, *api.OAuthIntegrationForCustomClients, *api.OAuthIntegrationForPartnerApplications,
		*api.PasswordPolicy, *api.Pipe, *api.PrimaryConnection,
		*api.ProcedureJava, *api.ProcedureJavascript, *api.ProcedurePython,
		*api.ProcedureSQL, *api.ProcedureScala, *api.QueueNotificationIntegration,
		*api.ResourceMonitor, *api.RowAccessPolicy, *api.SAML2Integration,
		*api.SCIMIntegration, *api.SecondaryConnection, *api.SecretWithAuthorizationCodeGrant,
		*api.SecretWithBasicAuthentication, *api.SecretWithClientCredentials, *api.SecretWithGenericString,
		*api.Sequence, *api.Service, *api.Share,
		*api.StorageIntegrationAWS, *api.StorageIntegrationAzure, *api.StorageIntegrationGCS,
		*api.StreamOnDirectoryTable, *api.StreamOnDynamicTable, *api.StreamOnExternalTable,
		*api.StreamOnTable, *api.StreamOnView, *api.Streamlit,
		*api.Table, *api.Tag, *api.Task,
		*api.User, *api.View, *api.Warehouse,
		*api.WebhookNotificationIntegration:
		return namedOperation
	default:
		return unknownOperation
	}
}
