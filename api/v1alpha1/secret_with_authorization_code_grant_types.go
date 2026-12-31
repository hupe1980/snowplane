package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SecretWithAuthorizationCodeGrantSpec defines the desired state of a Snowflake Secret
// with OAuth2 authorization code grant flow.
//
// +kubebuilder:validation:XValidation:rule="self.name == oldSelf.name",message="spec.name is immutable (delete and recreate)"
// +kubebuilder:validation:XValidation:rule="has(oldSelf.useRole) == has(self.useRole) && (!has(self.useRole) || self.useRole == oldSelf.useRole)",message="spec.useRole is immutable (delete and recreate the resource to change)"
// +kubebuilder:validation:XValidation:rule="(has(self.databaseRef) && !has(self.databaseName)) || (!has(self.databaseRef) && has(self.databaseName))",message="exactly one of spec.databaseRef or spec.databaseName must be set"
// +kubebuilder:validation:XValidation:rule="(has(self.schemaRef) && !has(self.schemaName)) || (!has(self.schemaRef) && has(self.schemaName))",message="exactly one of spec.schemaRef or spec.schemaName must be set"
// +kubebuilder:validation:XValidation:rule="has(oldSelf.databaseRef) == has(self.databaseRef) && (!has(self.databaseRef) || self.databaseRef == oldSelf.databaseRef)",message="spec.databaseRef is immutable (delete and recreate the resource to change)"
// +kubebuilder:validation:XValidation:rule="has(oldSelf.databaseName) == has(self.databaseName) && (!has(self.databaseName) || self.databaseName == oldSelf.databaseName)",message="spec.databaseName is immutable (delete and recreate the resource to change)"
// +kubebuilder:validation:XValidation:rule="has(oldSelf.schemaRef) == has(self.schemaRef) && (!has(self.schemaRef) || self.schemaRef == oldSelf.schemaRef)",message="spec.schemaRef is immutable (delete and recreate the resource to change)"
// +kubebuilder:validation:XValidation:rule="has(oldSelf.schemaName) == has(self.schemaName) && (!has(self.schemaName) || self.schemaName == oldSelf.schemaName)",message="spec.schemaName is immutable (delete and recreate the resource to change)"
// +kubebuilder:validation:XValidation:rule="!has(self.databaseName) || !self.databaseName.contains('.')",message="spec.databaseName must be a simple identifier, not a fully-qualified name"
// +kubebuilder:validation:XValidation:rule="!has(self.schemaName) || !self.schemaName.contains('.')",message="spec.schemaName must be a simple identifier, not a fully-qualified name; use spec.databaseName for the database part"
// +kubebuilder:validation:XValidation:rule="self.apiAuthentication == oldSelf.apiAuthentication",message="spec.apiAuthentication is immutable (delete and recreate)"
type SecretWithAuthorizationCodeGrantSpec struct {
	CommonSpec `json:",inline"`

	// Snowflake secret identifier (e.g. 'MY_SECRET').
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	Name string `json:"name"`

	// Reference to a Database CR in the same namespace.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.databaseRef is immutable"
	DatabaseRef *ObjectReference `json:"databaseRef,omitempty"`

	// Snowflake database identifier (e.g. 'ANALYTICS').
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.databaseName is immutable"
	DatabaseName *string `json:"databaseName,omitempty"`

	// Reference to a Schema CR in the same namespace.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.schemaRef is immutable"
	SchemaRef *ObjectReference `json:"schemaRef,omitempty"`

	// Snowflake schema identifier (e.g. 'PUBLIC').
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.schemaName is immutable"
	SchemaName *string `json:"schemaName,omitempty"`

	// Snowflake security integration name for API authentication.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	APIAuthentication string `json:"apiAuthentication"`

	// OAuthRefreshTokenRef selects a nonempty UTF-8 value from a Secret in the same namespace.
	OAuthRefreshTokenRef SecretKeyReference `json:"oauthRefreshTokenRef"`

	// Timestamp when the OAuth refresh token expires (e.g. '2025-01-06 20:00:00').
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	OAuthRefreshTokenExpiryTime string `json:"oauthRefreshTokenExpiryTime"`

	// Comment for the secret.
	// +optional
	// +kubebuilder:validation:MaxLength=10000
	Comment *string `json:"comment,omitempty" snowflake:"COMMENT"`
}

// SecretWithAuthorizationCodeGrantStatus defines the observed state of a Snowflake Secret
// with OAuth2 authorization code grant flow.
type SecretWithAuthorizationCodeGrantStatus struct {
	// CredentialVersion records the last applied Kubernetes Secret UID and resourceVersion.
	CredentialVersion string `json:"credentialVersion,omitempty"`
	CommonStatus      `json:",inline"`

	// Observed database name (resolved from ref or spec).
	// +optional
	DatabaseName string `json:"databaseName,omitempty"`

	// Observed schema name (resolved from ref or spec).
	// +optional
	SchemaName string `json:"schemaName,omitempty"`

	// Output from SHOW SECRETS.
	// +optional
	ShowOutput *SecretShowOutput `json:"showOutput,omitempty"`

	// Output from DESCRIBE SECRET.
	// +optional
	DescribeOutput *SecretDescribeOutput `json:"describeOutput,omitempty"`

	// Tracked parameters for UNSET operations.
	// +optional
	TrackedParameters []string `json:"trackedParameters,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=snowplane,shortName=swacg
// +kubebuilder:printcolumn:name="READY",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="SYNCED",type=string,JSONPath=`.status.conditions[?(@.type=="Synced")].status`
// +kubebuilder:printcolumn:name="DATABASE",type=string,JSONPath=`.status.databaseName`
// +kubebuilder:printcolumn:name="SCHEMA",type=string,JSONPath=`.status.schemaName`
// +kubebuilder:printcolumn:name="SNOWFLAKE-NAME",type=string,JSONPath=`.status.fullyQualifiedName`
// +kubebuilder:printcolumn:name="PROVIDER",type=string,JSONPath=`.spec.providerRef.name`,priority=1
// +kubebuilder:printcolumn:name="AGE",type=date,JSONPath=`.metadata.creationTimestamp`

// SecretWithAuthorizationCodeGrant is the Schema for the Snowflake Secret (OAuth2 Authorization Code Grant) API.
type SecretWithAuthorizationCodeGrant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SecretWithAuthorizationCodeGrantSpec   `json:"spec,omitempty"`
	Status SecretWithAuthorizationCodeGrantStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SecretWithAuthorizationCodeGrantList contains a list of SecretWithAuthorizationCodeGrant.
type SecretWithAuthorizationCodeGrantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SecretWithAuthorizationCodeGrant `json:"items"`
}

func init() {
	SchemeBuilder.Register(&SecretWithAuthorizationCodeGrant{}, &SecretWithAuthorizationCodeGrantList{})
}
