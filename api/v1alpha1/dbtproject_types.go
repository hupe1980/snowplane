package v1alpha1

import (
	"errors"
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DBTProjectSpec describes the expected deployment. The controller only reads project metadata.
// +kubebuilder:validation:XValidation:rule="has(oldSelf.useRole) == has(self.useRole) && (!has(self.useRole) || self.useRole == oldSelf.useRole)",message="spec.useRole is immutable (delete and recreate the resource to change)"
// +kubebuilder:validation:XValidation:rule="self.name == oldSelf.name && self.providerRef == oldSelf.providerRef",message="project name and provider are immutable"
// +kubebuilder:validation:XValidation:rule="has(self.managementPolicies) && has(self.managementPolicies.observeOnly) && self.managementPolicies.observeOnly && (!has(self.managementPolicies.adoptionPolicy) || self.managementPolicies.adoptionPolicy == 'fail-if-exists') && (!has(self.managementPolicies.createOrAlter) || !self.managementPolicies.createOrAlter)",message="DBTProject requires observeOnly without adoption or createOrAlter"
// +kubebuilder:validation:XValidation:rule="!has(self.deletionPolicy) || self.deletionPolicy == 'Orphan'",message="DBTProject only supports Orphan"
// +kubebuilder:validation:XValidation:rule="has(self.databaseRef) != has(self.databaseName) && has(self.schemaRef) != has(self.schemaName)",message="choose exactly one name or reference for both database and schema"
// +kubebuilder:validation:XValidation:rule="!has(self.repositoryRef.__namespace__)",message="repositoryRef must be local"
// +kubebuilder:validation:XValidation:rule="has(self.databaseRef) == has(oldSelf.databaseRef) && (!has(self.databaseRef) || self.databaseRef == oldSelf.databaseRef) && has(self.databaseName) == has(oldSelf.databaseName) && (!has(self.databaseName) || self.databaseName == oldSelf.databaseName)",message="database is immutable"
// +kubebuilder:validation:XValidation:rule="has(self.schemaRef) == has(oldSelf.schemaRef) && (!has(self.schemaRef) || self.schemaRef == oldSelf.schemaRef) && has(self.schemaName) == has(oldSelf.schemaName) && (!has(self.schemaName) || self.schemaName == oldSelf.schemaName)",message="schema is immutable"
type DBTProjectSpec struct {
	CommonSpec `json:",inline"`
	// Name is the exact Snowflake project identifier.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[^.]+$`
	Name string `json:"name"`
	// DatabaseRef references the parent database.
	DatabaseRef *ObjectReference `json:"databaseRef,omitempty"`
	// DatabaseName is an existing parent database identifier.
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[^.]+$`
	DatabaseName *string `json:"databaseName,omitempty"`
	// SchemaRef references the parent schema.
	SchemaRef *ObjectReference `json:"schemaRef,omitempty"`
	// SchemaName is an existing schema identifier.
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[^.]+$`
	SchemaName *string `json:"schemaName,omitempty"`
	// RepositoryRef names a Ready GitRepository in the same namespace, provider and schema.
	RepositoryRef ObjectReference `json:"repositoryRef"`
	// Commit is the full Git commit to compare against deployment history.
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{40}$`
	Commit string `json:"commit"`
	// ProjectDirectory is the reviewed relative path, or "." for the repository root.
	// Snowflake deployment history does not independently verify this path.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^(\.|[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*)$`
	ProjectDirectory string `json:"projectDirectory"`
	// Runtime is the expected dbt version reported by Snowflake.
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[0-9]+\.[0-9]+(\.[0-9]+)?$`
	Runtime string `json:"runtime"`
	// Target is the expected default dbt target.
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_-]+$`
	Target string `json:"target"`
}

var (
	dbtCommit    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	dbtDirectory = regexp.MustCompile(`^(\.|[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*)$`)
	dbtRuntime   = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)
	dbtTarget    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// ValidDBTSource applies the same immutable source and target constraints to
// inspection resources and the independent release command.
func ValidDBTSource(commit, directory, runtime, target string) bool {
	return dbtCommit.MatchString(commit) && len(directory) <= 512 && dbtDirectory.MatchString(directory) &&
		len(runtime) <= 64 && dbtRuntime.MatchString(runtime) && len(target) <= 255 && dbtTarget.MatchString(target)
}

// Validate rejects write intent even if admission is bypassed.
func (s *DBTProjectSpec) Validate() error {
	p := s.ManagementPolicies
	if !p.IsObserveOnly() || p.IsCreateOrAlter() ||
		(p.AdoptionPolicy != "" && p.AdoptionPolicy != AdoptionPolicyTypeFailIfExists) ||
		(s.DeletionPolicy != "" && s.DeletionPolicy != DeletionPolicyOrphan) {
		return errors.New("DBTProject requires observeOnly and Orphan without adoption or createOrAlter")
	}
	if s.Name == "" || strings.ContainsAny(s.Name, ".\x00") || s.RepositoryRef.Name == "" || s.RepositoryRef.Namespace != "" {
		return errors.New("a project name and local repository reference are required")
	}
	if !ValidDBTSource(s.Commit, s.ProjectDirectory, s.Runtime, s.Target) {
		return errors.New("invalid dbt commit, directory, runtime or target")
	}
	return errors.Join(s.CommonSpec.Validate(), validateDatabaseSource(s.DatabaseRef, s.DatabaseName), validateSchemaSource(s.SchemaRef, s.SchemaName))
}

// DBTProjectStatus contains deployment evidence only. A matching deployment
// does not establish a successful build or the integrity of live files.
type DBTProjectStatus struct {
	CommonStatus `json:",inline"`
	DatabaseName string `json:"databaseName,omitempty"`
	SchemaName   string `json:"schemaName,omitempty"`
	// DeploymentState compares the last reported deployment with the requested revision.
	// +kubebuilder:validation:Enum=DeploymentObserved;ProvenanceUnavailable;LegacyVersionModel;RevisionMismatch;SourceMismatch;SettingsMismatch
	DeploymentState string `json:"deploymentState,omitempty"`
	// ObservedCommit is populated only for a valid full Git commit.
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{40}$`
	ObservedCommit string `json:"observedCommit,omitempty"`
}

// DBTProject inspects Snowflake dbt deployment metadata without running project code.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=snowplane
// +kubebuilder:printcolumn:name="READY",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="DEPLOYMENT",type=string,JSONPath=`.status.deploymentState`
// +kubebuilder:printcolumn:name="SNOWFLAKE-NAME",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="AGE",type=date,JSONPath=`.metadata.creationTimestamp`
type DBTProject struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              DBTProjectSpec   `json:"spec"`
	Status            DBTProjectStatus `json:"status,omitempty"`
}

// DBTProjectList contains a list of DBTProjects.
// +kubebuilder:object:root=true
type DBTProjectList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DBTProject `json:"items"`
}

func init() { SchemeBuilder.Register(&DBTProject{}, &DBTProjectList{}) }
