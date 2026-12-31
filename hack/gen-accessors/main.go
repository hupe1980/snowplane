//go:build ignore

// This program generates ManagedResource accessor methods for all CRD types.
// It reads type definitions from this file and produces zz_generated_accessors.go
// in the api/v1alpha1 package.
//
// Usage:
//
//	go run hack/gen-accessors/main.go
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"strings"
	"text/template"
)

// OwnerSource describes where GetOwner reads from.
type OwnerSource int

const (
	// OwnerFromShowOutputOwner reads Status.ShowOutput.Owner.
	OwnerFromShowOutputOwner OwnerSource = iota
	// OwnerFromShowOutputGrantedBy reads Status.ShowOutput.GrantedBy.
	OwnerFromShowOutputGrantedBy
	// OwnerEmpty always returns "".
	OwnerEmpty
)

// TrackedParamsMode describes how TrackedParameters is handled.
type TrackedParamsMode int

const (
	// TrackedParamsFromStatus reads/writes Status.TrackedParameters.
	TrackedParamsFromStatus TrackedParamsMode = iota
	// TrackedParamsNil returns nil and no-ops the setter.
	TrackedParamsNil
)

// TypeDef describes a CRD type for accessor generation.
type TypeDef struct {
	// TypeName is the Go type name (e.g. "Database").
	TypeName string
	// Receiver is the short variable name (e.g. "d" for Database).
	Receiver string
	// SkipGetSpecName skips generating GetSpecName (stays hand-written).
	SkipGetSpecName bool
	// Owner source.
	Owner OwnerSource
	// OwnerComment is an optional comment for GetOwner when it returns "".
	OwnerComment string
	// TrackedParams mode.
	TrackedParams TrackedParamsMode
	// HasDatabaseScope indicates the type has Status.DatabaseName.
	HasDatabaseScope bool
	// HasSchemaScope indicates the type has Status.SchemaName.
	HasSchemaScope bool
}

// OwnerString returns a stable string key for template comparison,
// decoupling the template from iota ordering.
func (td TypeDef) OwnerString() string {
	switch td.Owner {
	case OwnerFromShowOutputOwner:
		return "ShowOutputOwner"
	case OwnerFromShowOutputGrantedBy:
		return "ShowOutputGrantedBy"
	default:
		return "Empty"
	}
}

// TrackedParamsString returns a stable string key for template comparison.
func (td TypeDef) TrackedParamsString() string {
	switch td.TrackedParams {
	case TrackedParamsFromStatus:
		return "FromStatus"
	default:
		return "Nil"
	}
}

var types = []TypeDef{
	// Pattern A1 — Standard resources with ShowOutput.Owner
	{TypeName: "Database", Receiver: "d", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "Schema", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true},
	{TypeName: "Warehouse", Receiver: "w", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "User", Receiver: "u", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "AccountRole", Receiver: "r", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "DatabaseRole", Receiver: "r", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true},
	{TypeName: "Tag", Receiver: "t", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "MaskingPolicy", Receiver: "mp", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "RowAccessPolicy", Receiver: "rap", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ExternalStage", Receiver: "es", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "InternalStage", Receiver: "is", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "StreamOnTable", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "StreamOnView", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "StreamOnExternalTable", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "StreamOnDirectoryTable", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "StreamOnDynamicTable", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "Task", Receiver: "t", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "Alert", Receiver: "a", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "View", Receiver: "v", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "Table", Receiver: "t", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// Pattern A2 — Standard resources without owner column
	{TypeName: "NetworkPolicy", Receiver: "np", Owner: OwnerEmpty, OwnerComment: "SHOW NETWORK POLICIES does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "ResourceMonitor", Receiver: "rm", Owner: OwnerEmpty, OwnerComment: "SHOW RESOURCE MONITORS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "ExternalVolume", Receiver: "ev", Owner: OwnerEmpty, OwnerComment: "SHOW EXTERNAL VOLUMES does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "StorageIntegrationAWS", Receiver: "sia", Owner: OwnerEmpty, OwnerComment: "SHOW STORAGE INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "StorageIntegrationAzure", Receiver: "siaz", Owner: OwnerEmpty, OwnerComment: "SHOW STORAGE INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "StorageIntegrationGCS", Receiver: "sig", Owner: OwnerEmpty, OwnerComment: "SHOW STORAGE INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},

	// Cortex Search Service — schema-scoped, no owner column in SHOW
	{TypeName: "CortexSearchService", Receiver: "css", Owner: OwnerEmpty, OwnerComment: "SHOW CORTEX SEARCH SERVICES does not return an owner column.", TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// Pattern A3 — Schema-level resources with ShowOutput.Owner
	{TypeName: "FileFormat", Receiver: "ff", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "Pipe", Receiver: "p", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "DynamicTable", Receiver: "dt", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	{TypeName: "EmailNotificationIntegration", Receiver: "eni", Owner: OwnerEmpty, OwnerComment: "SHOW NOTIFICATION INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "QueueNotificationIntegration", Receiver: "qni", Owner: OwnerEmpty, OwnerComment: "SHOW NOTIFICATION INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "WebhookNotificationIntegration", Receiver: "wni", Owner: OwnerEmpty, OwnerComment: "SHOW NOTIFICATION INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "SAML2Integration", Receiver: "si", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "SCIMIntegration", Receiver: "sci", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "ExternalOAuthIntegration", Receiver: "eoi", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "FailoverGroup", Receiver: "fg", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "APIIntegration", Receiver: "ai", Owner: OwnerEmpty, OwnerComment: "SHOW API INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "SecondaryDatabase", Receiver: "sd", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "SharedDatabase", Receiver: "shd", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "PasswordPolicy", Receiver: "pp", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "AuthenticationPolicy", Receiver: "ap", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "NetworkRule", Receiver: "nr", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "Sequence", Receiver: "seq", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ExternalTable", Receiver: "et", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "MaterializedView", Receiver: "mv", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ProcedureSQL", Receiver: "p", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ProcedureJavascript", Receiver: "p", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ProcedurePython", Receiver: "p", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ProcedureJava", Receiver: "p", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ProcedureScala", Receiver: "p", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "FunctionSQL", Receiver: "f", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "FunctionJavascript", Receiver: "f", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "FunctionPython", Receiver: "f", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "FunctionJava", Receiver: "f", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "FunctionScala", Receiver: "f", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// Secret types (schema-level, owner from SHOW)
	{TypeName: "SecretWithClientCredentials", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "SecretWithAuthorizationCodeGrant", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "SecretWithBasicAuthentication", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "SecretWithGenericString", Receiver: "s", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// API Authentication Integration types (account-level, no owner)
	{TypeName: "APIAuthenticationIntegrationWithClientCredentials", Receiver: "a", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "APIAuthenticationIntegrationWithAuthorizationCodeGrant", Receiver: "a", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "APIAuthenticationIntegrationWithJWTBearer", Receiver: "a", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},

	// Pattern B — Grant resources (custom GetSpecName)
	{TypeName: "GrantPrivilegesToAccountRole", Receiver: "r", SkipGetSpecName: true, Owner: OwnerFromShowOutputGrantedBy, TrackedParams: TrackedParamsNil},
	{TypeName: "GrantPrivilegesToDatabaseRole", Receiver: "r", SkipGetSpecName: true, Owner: OwnerFromShowOutputGrantedBy, TrackedParams: TrackedParamsNil},
	{TypeName: "GrantPrivilegesToShare", Receiver: "r", SkipGetSpecName: true, Owner: OwnerFromShowOutputGrantedBy, TrackedParams: TrackedParamsNil},

	// Pattern C — GrantOwnership (custom GetSpecName, nil tracked params)
	{TypeName: "GrantOwnership", Receiver: "g", SkipGetSpecName: true, Owner: OwnerEmpty, TrackedParams: TrackedParamsNil},

	// Pattern D — Role assignment resources (custom GetSpecName, GrantedBy owner)
	{TypeName: "AccountRoleAssignment", Receiver: "a", SkipGetSpecName: true, Owner: OwnerFromShowOutputGrantedBy, TrackedParams: TrackedParamsNil},
	{TypeName: "DatabaseRoleAssignment", Receiver: "d", SkipGetSpecName: true, Owner: OwnerFromShowOutputGrantedBy, TrackedParams: TrackedParamsNil},

	// Pattern E — Tag association resources (custom GetSpecName, no owner, no tracked params)
	{TypeName: "TagAssociation", Receiver: "ta", SkipGetSpecName: true, Owner: OwnerEmpty, OwnerComment: "Tag associations do not have an owner.", TrackedParams: TrackedParamsNil},

	// Pattern F — Policy attachment resources (custom GetSpecName, no owner, no tracked params)
	{TypeName: "NetworkPolicyAttachment", Receiver: "npa", SkipGetSpecName: true, Owner: OwnerEmpty, OwnerComment: "Network policy attachments do not have an owner.", TrackedParams: TrackedParamsNil},
	{TypeName: "PasswordPolicyAttachment", Receiver: "ppa", SkipGetSpecName: true, Owner: OwnerEmpty, OwnerComment: "Password policy attachments do not have an owner.", TrackedParams: TrackedParamsNil},
	{TypeName: "MaskingPolicyApplication", Receiver: "mpa", SkipGetSpecName: true, Owner: OwnerEmpty, OwnerComment: "Masking policy applications do not have an owner.", TrackedParams: TrackedParamsNil},

	// Pattern G — Table constraint resources (custom GetSpecName, no owner, no tracked params)
	{TypeName: "TableConstraint", Receiver: "tc", SkipGetSpecName: true, Owner: OwnerEmpty, OwnerComment: "Table constraints do not have an owner.", TrackedParams: TrackedParamsNil},

	// Pattern H — SQLStatement escape-hatch (no ShowOutput, no owner, no tracked params, no spec.name)
	{TypeName: "SQLStatement", Receiver: "s", SkipGetSpecName: true, Owner: OwnerEmpty, OwnerComment: "SQLStatement executes arbitrary SQL and has no Snowflake owner.", TrackedParams: TrackedParamsNil},

	// Share (account-level, no owner column)
	{TypeName: "Share", Receiver: "sh", Owner: OwnerEmpty, OwnerComment: "SHOW SHARES does not expose an owner column in all contexts.", TrackedParams: TrackedParamsFromStatus},

	// External Function (schema-scoped, owner from SHOW)
	{TypeName: "ExternalFunction", Receiver: "ef", Owner: OwnerEmpty, OwnerComment: "SHOW EXTERNAL FUNCTIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// SPCS — Snowpark Container Services
	{TypeName: "ComputePool", Receiver: "cp", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus},
	{TypeName: "Service", Receiver: "svc", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "ImageRepository", Receiver: "ir", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// App Development
	{TypeName: "GitRepository", Receiver: "gr", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "DBTProject", Receiver: "p", Owner: OwnerEmpty, TrackedParams: TrackedParamsNil, HasDatabaseScope: true, HasSchemaScope: true},
	{TypeName: "Streamlit", Receiver: "st", Owner: OwnerFromShowOutputOwner, TrackedParams: TrackedParamsFromStatus, HasDatabaseScope: true, HasSchemaScope: true},

	// OAuth Integrations (account-level, no owner)
	{TypeName: "OAuthIntegrationForCustomClients", Receiver: "occ", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "OAuthIntegrationForPartnerApplications", Receiver: "opa", Owner: OwnerEmpty, OwnerComment: "SHOW SECURITY INTEGRATIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},

	// Connections (account-level, no owner)
	{TypeName: "PrimaryConnection", Receiver: "pc", Owner: OwnerEmpty, OwnerComment: "SHOW CONNECTIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
	{TypeName: "SecondaryConnection", Receiver: "sc", Owner: OwnerEmpty, OwnerComment: "SHOW CONNECTIONS does not return an owner column.", TrackedParams: TrackedParamsFromStatus},
}

const accessorTmpl = `// Code generated by hack/gen-accessors/main.go; DO NOT EDIT.

package v1alpha1

import (
    "strings"
    metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func quotedScope(name string) string {
    return "\"" + strings.ReplaceAll(name, "\"", "\"\"") + "\""
}

{{ range .Types }}
// ---------------------------------------------------------------------------
// {{ .TypeName }}
// ---------------------------------------------------------------------------

func ({{ .Receiver }} *{{ .TypeName }}) GetConditions() []metav1.Condition {
	return {{ .Receiver }}.Status.Conditions
}

func ({{ .Receiver }} *{{ .TypeName }}) SetConditions(conditions []metav1.Condition) {
	{{ .Receiver }}.Status.Conditions = conditions
}

func ({{ .Receiver }} *{{ .TypeName }}) GetDeletionPolicy() DeletionPolicy {
	if {{ .Receiver }}.Spec.DeletionPolicy == "" {
		return DeletionPolicyOrphan
	}

	return {{ .Receiver }}.Spec.DeletionPolicy
}

func ({{ .Receiver }} *{{ .TypeName }}) GetFullyQualifiedName() string {
	return {{ .Receiver }}.Status.FullyQualifiedName
}

func ({{ .Receiver }} *{{ .TypeName }}) GetProviderRef() ProviderReference {
	return {{ .Receiver }}.Spec.ProviderRef
}
{{ if not .SkipGetSpecName }}
func ({{ .Receiver }} *{{ .TypeName }}) GetSpecName() string {
	return {{ .Receiver }}.Spec.Name
}
{{ end }}

func ({{ .Receiver }} *{{ .TypeName }}) GetUseRole() *string {
	return {{ .Receiver }}.Spec.UseRole
}

func ({{ .Receiver }} *{{ .TypeName }}) GetPaused() bool {
	return {{ .Receiver }}.Spec.Paused
}

func ({{ .Receiver }} *{{ .TypeName }}) GetManagementPolicies() ManagementPolicies {
	return {{ .Receiver }}.Spec.ManagementPolicies
}

func ({{ .Receiver }} *{{ .TypeName }}) SetCreateOrAlter(val *bool) {
	{{ .Receiver }}.Spec.ManagementPolicies.CreateOrAlter = val
}

func ({{ .Receiver }} *{{ .TypeName }}) GetCommonStatus() *CommonStatus {
	return &{{ .Receiver }}.Status.CommonStatus
}

func ({{ .Receiver }} *{{ .TypeName }}) GetObservedGeneration() int64 {
	return {{ .Receiver }}.Status.ObservedGeneration
}

func ({{ .Receiver }} *{{ .TypeName }}) SetObservedGeneration(val int64) {
	{{ .Receiver }}.Status.ObservedGeneration = val
}

func ({{ .Receiver }} *{{ .TypeName }}) GetLastAppliedSpecHash() string {
	return {{ .Receiver }}.Status.LastAppliedSpecHash
}

func ({{ .Receiver }} *{{ .TypeName }}) SetLastAppliedSpecHash(val string) {
	{{ .Receiver }}.Status.LastAppliedSpecHash = val
}

func ({{ .Receiver }} *{{ .TypeName }}) GetLastReconcileTime() *metav1.Time {
	return {{ .Receiver }}.Status.LastReconcileTime
}

func ({{ .Receiver }} *{{ .TypeName }}) SetLastReconcileTime(val *metav1.Time) {
	{{ .Receiver }}.Status.LastReconcileTime = val
}

func ({{ .Receiver }} *{{ .TypeName }}) ValidateSpec() error {
	return {{ .Receiver }}.Spec.Validate()
}

func ({{ .Receiver }} *{{ .TypeName }}) ComputeSpecHash() (string, error) {
	return ComputeSpecHash({{ .Receiver }}.Spec)
}

{{ if eq .OwnerString "ShowOutputOwner" }}
func ({{ .Receiver }} *{{ .TypeName }}) GetOwner() string {
	if {{ .Receiver }}.Status.ShowOutput != nil {
		return {{ .Receiver }}.Status.ShowOutput.Owner
	}

	return ""
}
{{ else if eq .OwnerString "ShowOutputGrantedBy" }}
func ({{ .Receiver }} *{{ .TypeName }}) GetOwner() string {
	if {{ .Receiver }}.Status.ShowOutput != nil {
		return {{ .Receiver }}.Status.ShowOutput.GrantedBy
	}

	return ""
}
{{ else }}{{/* Empty */}}
func ({{ .Receiver }} *{{ .TypeName }}) GetOwner() string {
{{- if .OwnerComment }}
	// {{ .OwnerComment }}
{{- end }}
	return ""
}
{{ end }}

{{ if eq .TrackedParamsString "FromStatus" }}
func ({{ .Receiver }} *{{ .TypeName }}) GetTrackedParametersList() []string {
	return {{ .Receiver }}.Status.TrackedParameters
}

func ({{ .Receiver }} *{{ .TypeName }}) SetTrackedParametersList(val []string) {
	{{ .Receiver }}.Status.TrackedParameters = val
}
{{ else }}{{/* Nil */}}
func ({{ .Receiver }} *{{ .TypeName }}) GetTrackedParametersList() []string { return nil }

func ({{ .Receiver }} *{{ .TypeName }}) SetTrackedParametersList(_ []string) {}
{{ end }}
{{ if .HasDatabaseScope }}
func ({{ .Receiver }} *{{ .TypeName }}) GetScopeDatabaseName() string {
	return {{ .Receiver }}.Status.DatabaseName
}

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecDatabaseRef() *ObjectReference {
	return {{ .Receiver }}.Spec.DatabaseRef
}

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecDatabaseName() *string {
	return {{ .Receiver }}.Spec.DatabaseName
}
{{ else if or (eq .TypeName "Database") (eq .TypeName "SecondaryDatabase") (eq .TypeName "SharedDatabase") }}
func ({{ .Receiver }} *{{ .TypeName }}) GetScopeDatabaseName() string { return quotedScope({{ .Receiver }}.Spec.Name) }

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecDatabaseRef() *ObjectReference { return nil }

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecDatabaseName() *string { return nil }
{{ end }}
{{ if .HasSchemaScope }}
func ({{ .Receiver }} *{{ .TypeName }}) GetScopeSchemaName() string {
	return {{ .Receiver }}.Status.SchemaName
}

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecSchemaRef() *ObjectReference {
	return {{ .Receiver }}.Spec.SchemaRef
}

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecSchemaName() *string {
	return {{ .Receiver }}.Spec.SchemaName
}
{{ else if or .HasDatabaseScope (eq .TypeName "Database") (eq .TypeName "SecondaryDatabase") (eq .TypeName "SharedDatabase") }}
func ({{ .Receiver }} *{{ .TypeName }}) GetScopeSchemaName() string { return {{if eq .TypeName "Schema"}}quotedScope({{ .Receiver }}.Spec.Name){{else}}""{{end}} }

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecSchemaRef() *ObjectReference { return nil }

func ({{ .Receiver }} *{{ .TypeName }}) GetSpecSchemaName() *string { return nil }
{{ end }}
{{ end }}`

func main() {
	tmpl, err := template.New("accessors").Parse(accessorTmpl)
	if err != nil {
		fmt.Fprintf(os.Stderr, "template parse error: %v\n", err)
		os.Exit(1)
	}

	var buf bytes.Buffer
	data := struct {
		Types []TypeDef
	}{
		Types: types,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		fmt.Fprintf(os.Stderr, "template execute error: %v\n", err)
		os.Exit(1)
	}

	// gofmt the output
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		// Write unformatted for debugging
		fmt.Fprintf(os.Stderr, "gofmt error: %v\n", err)
		fmt.Fprintf(os.Stderr, "unformatted output:\n%s\n", buf.String())
		os.Exit(1)
	}

	outPath := "zz_generated_accessors.go"

	// If running from the repo root (e.g. via justfile), write to api/v1alpha1/.
	if _, err := os.Stat("api/v1alpha1"); err == nil {
		outPath = "api/v1alpha1/zz_generated_accessors.go"
	}
	if err := os.WriteFile(outPath, formatted, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write error: %v\n", err)
		os.Exit(1)
	}

	// Count methods and lines
	lineCount := strings.Count(string(formatted), "\n")
	methodCount := strings.Count(string(formatted), "func (")
	fmt.Printf("Generated %s: %d methods across %d types (%d lines)\n", outPath, methodCount, len(types), lineCount)

	// Also generate the FieldExport CEL kind allowlist.
	generateFieldExportKinds()
}

// generateFieldExportKinds writes zz_generated_fieldexport_kinds.go containing
// the list of valid FieldExport source kinds derived from the gen-accessors
// type registry. This ensures the CEL allowlist in fieldexport_types.go stays
// in sync with the registered types.
func generateFieldExportKinds() {
	// Build sorted kind names and the CEL list string.
	var kindQuoted []string

	for _, t := range types {
		kindQuoted = append(kindQuoted, "'"+t.TypeName+"'")
	}

	celList := strings.Join(kindQuoted, ",")

	src := fmt.Sprintf(`// Code generated by hack/gen-accessors/main.go; DO NOT EDIT.

package v1alpha1

// FieldExportValidKinds is the authoritative list of CRD kind names that can
// be used as FieldExport sources. It is generated from the gen-accessors type
// registry and MUST match the CEL allowlist in fieldexport_types.go.
var FieldExportValidKinds = []string{
%s}

// FieldExportCELKindList returns the CEL-formatted kind list for the
// FieldExport XValidation rule: "'Kind1','Kind2',...".
func FieldExportCELKindList() string {
	return "%s"
}
`, func() string {
		var lines []string
		for _, t := range types {
			lines = append(lines, "\t\""+t.TypeName+"\",\n")
		}
		return strings.Join(lines, "")
	}(), celList)

	formatted, err := format.Source([]byte(src))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofmt error for fieldexport kinds: %v\n", err)
		os.Exit(1)
	}

	outPath := "zz_generated_fieldexport_kinds.go"
	if _, err := os.Stat("api/v1alpha1"); err == nil {
		outPath = "api/v1alpha1/zz_generated_fieldexport_kinds.go"
	}

	if err := os.WriteFile(outPath, formatted, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Generated %s: %d valid FieldExport kinds\n", outPath, len(types))
}
