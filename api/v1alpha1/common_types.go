package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ObjectReference selects a Kubernetes resource by name and namespace.
type ObjectReference struct {
	// Name of the referent.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	Name string `json:"name"`

	// Namespace defaults to the local namespace. Remote references require provider approval.
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// SecretKeyReference contains enough information to locate the referenced
// Kubernetes Secret and the specific key within it.
type SecretKeyReference struct {
	// Name of the Kubernetes Secret.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	Name string `json:"name"`

	// Namespace must be empty or match the referring resource. Secret access is always local.
	Namespace string `json:"namespace,omitempty"`

	// Key within the Secret data to select.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	Key string `json:"key"`
}

// SecretBinding binds a Snowflake secret to a variable name for use in procedure/function handler code.
// Secrets must be allowed by an external access integration specified in the same resource.
type SecretBinding struct {
	// SecretName is the fully qualified name of the Snowflake secret
	// (e.g. "MY_DB"."MY_SCHEMA"."MY_SECRET").
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	SecretName string `json:"secretName"`

	// VariableName is the variable name used to reference the secret in handler code.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	VariableName string `json:"variableName"`
}

// ProviderReference selects a ProviderConfig by name and optionally by namespace.
type ProviderReference struct {
	// Name of the ProviderConfig to use.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:default="default"
	Name string `json:"name,omitempty"`

	// Namespace defaults to the local namespace. Only an explicitly delegated
	// Schema can use a remote provider.
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// DeletionPolicy specifies what happens to the external resource when the
// Kubernetes CR is deleted.
type DeletionPolicy string

const (
	// DeletionPolicyDelete requests remote cleanup on supported kinds.
	DeletionPolicyDelete DeletionPolicy = "Delete"

	// DeletionPolicyOrphan leaves the Snowflake resource intact on CR deletion.
	DeletionPolicyOrphan DeletionPolicy = "Orphan"
)

// AdoptionPolicy controls how the reconciler handles pre-existing
// Snowflake resources on first reconciliation.
// +kubebuilder:validation:Enum=adopt;"fail-if-exists"
type AdoptionPolicy string

const (
	// AdoptionPolicyTypeAdopt allows the reconciler to adopt an existing
	// Snowflake resource, populating status from the current state.
	AdoptionPolicyTypeAdopt AdoptionPolicy = "adopt"

	// AdoptionPolicyTypeFailIfExists (the default) causes the reconciler to
	// return a terminal error when the Snowflake resource already exists.
	AdoptionPolicyTypeFailIfExists AdoptionPolicy = "fail-if-exists"
)

// DriftPolicy controls whether detected drift is corrected or only reported.
// +kubebuilder:validation:Enum=correct;"detect-only"
type DriftPolicy string

const (
	// DriftPolicyCorrect is the default: the reconciler issues ALTER
	// statements to bring Snowflake state in line with the spec.
	DriftPolicyCorrect DriftPolicy = "correct"

	// DriftPolicyDetectOnly reports external changes but still applies spec changes.
	DriftPolicyDetectOnly DriftPolicy = "detect-only"
)

// ManagementPolicies controls adoption, observation and updates.
type ManagementPolicies struct {
	// AdoptionPolicy requires explicit adoption of an existing, visible object.
	// +kubebuilder:default="fail-if-exists"
	// +optional
	AdoptionPolicy AdoptionPolicy `json:"adoptionPolicy,omitempty"`

	// DriftPolicy controls correction of external changes. Both modes allow spec updates.
	// +kubebuilder:default=correct
	// +optional
	DriftPolicy DriftPolicy `json:"driftPolicy,omitempty"`

	// CreateOrAlter opts into full definitions on supported kinds. Omitted
	// properties may reset. Updates use targeted ALTER by default.
	// +kubebuilder:default=false
	// +optional
	CreateOrAlter *bool `json:"createOrAlter,omitempty"`

	// ObserveOnly reads status without taking ownership or changing Snowflake.
	// Removing the resource leaves the target intact.
	// +optional
	ObserveOnly *bool `json:"observeOnly,omitempty"`
}

// IsCreateOrAlter reports an explicit request to manage the full definition.
func (m ManagementPolicies) IsCreateOrAlter() bool {
	return m.CreateOrAlter != nil && *m.CreateOrAlter
}

// IsObserveOnly returns true when the resource is in observe-only mode.
// In this mode the controller never issues CREATE, ALTER, or DROP.
func (m ManagementPolicies) IsObserveOnly() bool {
	if m.ObserveOnly == nil {
		return false
	}

	return *m.ObserveOnly
}

// IsDetectOnly returns true when the drift policy is set to detect-only.
func (m ManagementPolicies) IsDetectOnly() bool {
	return m.DriftPolicy == DriftPolicyDetectOnly
}

// DerefBool returns the value of a bool pointer, or false if nil.
// Use this when bridging *bool CRD spec fields to plain bool parameters
// (e.g. Snowflake CREATE options that take bool).
func DerefBool(b *bool) bool {
	if b == nil {
		return false
	}

	return *b
}

// CommonSpec contains fields shared by all managed resource specs.
type CommonSpec struct {
	// DeletionPolicy retains the target by default. Delete requests remote cleanup.
	// Database, Schema, SecondaryDatabase and SharedDatabase only allow Orphan.
	// +kubebuilder:default=Orphan
	// +kubebuilder:validation:Enum=Delete;Orphan
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`

	// ProviderRef references the ProviderConfig to use for Snowflake connectivity.
	ProviderRef ProviderReference `json:"providerRef"`

	// UseRole specifies the Snowflake role to activate via USE ROLE before
	// CREATE/ALTER/DROP operations. In Snowflake's DAC model the role active
	// at CREATE time becomes the object owner, so this field indirectly
	// controls initial ownership.
	// This field is immutable after the resource has been created in Snowflake.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	UseRole *string `json:"useRole,omitempty"`

	// Paused suspends Snowflake operations. Local retention can still finish.
	// +optional
	Paused bool `json:"paused,omitempty"`

	// ManagementPolicies specifies lifecycle policies for this resource.
	// +optional
	ManagementPolicies ManagementPolicies `json:"managementPolicies,omitempty"`
}

// BindingPhase records how far the controller got at the external write boundary.
// +kubebuilder:validation:Enum=Executing;Created;Managed;Reverting;Held;Verifying;Retained
type BindingPhase string

const (
	// BindingRetained relinquishes authority before releasing the ownership record.
	BindingRetained BindingPhase = "Retained"
	// BindingHeld blocks a write after ownership evidence becomes inconclusive.
	BindingHeld BindingPhase = "Held"
	// BindingVerifying records an acknowledged change awaiting verification.
	BindingVerifying BindingPhase = "Verifying"
	// BindingExecuting fences writes until the acknowledgement is stored.
	BindingExecuting BindingPhase = "Executing"
	// BindingReverting fences a reversal until the finalizer is removed.
	BindingReverting BindingPhase = "Reverting"
	// BindingCreated means the service acknowledged creation but observation is pending.
	BindingCreated BindingPhase = "Created"
	// BindingManaged means the controller confirmed creation or explicit adoption.
	BindingManaged BindingPhase = "Managed"
)

// ResourceBinding identifies the target independently of the current spec.
type ResourceBinding struct {
	// VerificationReads counts inconclusive observations after acknowledgement.
	VerificationReads int32 `json:"verificationReads,omitempty"`
	// ProviderUID prevents a replacement provider from inheriting write authority.
	ProviderUID string `json:"providerUID,omitempty"`
	// Origin records how the resource acquired the target. Missing evidence cannot authorize writes.
	// +kubebuilder:validation:Enum=Create;Adopt
	Origin string `json:"origin,omitempty"`
	// OwnerUID prevents transferring management between Kubernetes objects.
	OwnerUID string `json:"ownerUID,omitempty"`
	// AttemptGeneration ties an in-flight write to the requested version.
	AttemptGeneration int64 `json:"attemptGeneration,omitempty"`
	// PendingSince records the start of bounded verification.
	PendingSince *metav1.Time `json:"pendingSince,omitempty"`

	// Region is the measured Snowflake region.
	Region string `json:"region,omitempty"`
	// Account is the Snowflake account identifier used for the binding.
	Account string `json:"account"`
	// Identifier is the adapter's exact external target, including its scope.
	Identifier string `json:"identifier"`
	// Phase records whether a write is pending, confirmed or fully reconciled.
	Phase BindingPhase `json:"phase"`
}

// ObservationSource links a successful read to the exact resource and provider revision.
type ObservationSource struct {
	// CredentialVersion must match the provider revision used for observation.
	CredentialVersion  string `json:"credentialVersion"`
	ProviderIdentity   `json:",inline"`
	ProviderUID        string `json:"providerUID"`
	ProviderGeneration int64  `json:"providerGeneration"`
	ResourceUID        string `json:"resourceUID"`
}

// Comparison presents only field paths and a result for the specified generation.
// A match covers observable, explicitly managed fields. No values are serialized.
type Comparison struct {
	ObservedGeneration int64 `json:"observedGeneration"`
	// +kubebuilder:validation:Enum=Match;Change;Conflict;Incomplete
	Outcome string `json:"outcome"`
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=96
	Fields    []string `json:"fields,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

// CommonStatus contains fields shared by all managed resource statuses.
type CommonStatus struct {
	Comparison *Comparison        `json:"comparison,omitempty"`
	Source     *ObservationSource `json:"source,omitempty"`
	// Binding records the external target and the last confirmed write phase.
	// Observation alone never establishes a binding.
	Binding *ResourceBinding `json:"binding,omitempty"`

	// ObservedGeneration is the most recent metadata.generation observed by the controller.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the resource's state.
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// FullyQualifiedName is the Snowflake fully qualified identifier for this resource.
	FullyQualifiedName string `json:"fullyQualifiedName,omitempty"`

	// LastAppliedSpecHash is the SHA-256 hash of the spec as of the last
	// successful reconciliation. The reconciler uses this to distinguish
	// spec changes (user edited the CR) from external drift (Snowflake
	// state diverged without a spec change). The hash describes desired fields only.
	LastAppliedSpecHash string `json:"lastAppliedSpecHash,omitempty"`

	// LastReconcileTime is the timestamp of the most recent successful
	// reconciliation. Useful for SLO monitoring and diagnosing whether
	// reconciliation is running for a specific resource.
	LastReconcileTime *metav1.Time `json:"lastReconcileTime,omitempty"`
}

// ComputeSpecHash returns the hex-encoded SHA-256 hash of a spec struct.
// The spec is JSON-serialised for deterministic output. This is used to
// detect spec changes independent of the metadata generation counter.
func ComputeSpecHash(spec interface{}) (string, error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("ComputeSpecHash: json.Marshal failed: %w", err)
	}

	h := sha256.Sum256(data)

	return hex.EncodeToString(h[:]), nil
}

// SecurityIntegrationShowOutput mirrors the SHOW SECURITY INTEGRATIONS output stored in status.
// This type is shared across SecurityIntegration-derived CRDs (APIAuthenticationIntegration variants,
// ExternalOAuthIntegration, SAML2Integration, SCIMIntegration).
type SecurityIntegrationShowOutput struct {
	// CreatedOn is the timestamp when the integration was created.
	CreatedOn string `json:"createdOn,omitempty"`

	// Name is the integration name as returned by Snowflake.
	Name string `json:"name,omitempty"`

	// Type is the integration type.
	Type string `json:"type,omitempty"`

	// Category is the integration category (SECURITY).
	Category string `json:"category,omitempty"`

	// Enabled indicates whether the integration is active.
	Enabled bool `json:"enabled,omitempty" snowflake:"ENABLED,nounset"`

	// Comment is the integration description.
	Comment string `json:"comment,omitempty" snowflake:"COMMENT"`
}
