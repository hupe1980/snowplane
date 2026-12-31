//go:build integration

package integration

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

// TestDBTProjectAdmission submits the sample and verifies the API server's
// safety boundary for creates and updates, before any controller runs.
func TestDBTProjectAdmission(t *testing.T) {
	if os.Getenv("USE_EXISTING_CLUSTER") == "true" {
		t.Skip("requires isolated envtest")
	}
	data, err := os.ReadFile("../../config/samples/dbtproject_basic.yaml")
	require.NoError(t, err)
	var project api.DBTProject
	require.NoError(t, yaml.UnmarshalStrict(data, &project))
	project.Namespace = testNamespace
	for name, change := range map[string]func(*api.DBTProjectSpec){
		"unspecified": func(s *api.DBTProjectSpec) { s.ManagementPolicies.ObserveOnly = nil },
		"write":       func(s *api.DBTProjectSpec) { v := false; s.ManagementPolicies.ObserveOnly = &v },
		"alter":       func(s *api.DBTProjectSpec) { v := true; s.ManagementPolicies.CreateOrAlter = &v },
		"adopt":       func(s *api.DBTProjectSpec) { s.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt },
		"delete":      func(s *api.DBTProjectSpec) { s.DeletionPolicy = api.DeletionPolicyDelete },
		"remote":      func(s *api.DBTProjectSpec) { s.RepositoryRef.Namespace = "different" },
		"branch":      func(s *api.DBTProjectSpec) { s.Commit = "main" },
		"path":        func(s *api.DBTProjectSpec) { s.ProjectDirectory = "app/../prod" },
		"version":     func(s *api.DBTProjectSpec) { s.Runtime = "latest" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := project.DeepCopy()
			change(&changed.Spec)
			err := k8sClient.Create(ctx, changed, client.DryRunAll, client.FieldValidation(metav1.FieldValidationStrict))
			require.Truef(t, apierrors.IsInvalid(err), "expected invalid resource, got %v", err)
		})
	}
	project.Spec.DeletionPolicy = ""
	require.NoError(t, k8sClient.Create(ctx, &project, client.FieldValidation(metav1.FieldValidationStrict)))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, &project)) })
	require.Equal(t, api.DeletionPolicyOrphan, project.Spec.DeletionPolicy)
	for name, change := range map[string]func(*api.DBTProjectSpec){
		"provider": func(s *api.DBTProjectSpec) { s.ProviderRef.Name = "other" },
		"role":     func(s *api.DBTProjectSpec) { v := "OTHER"; s.UseRole = &v },
		"name":     func(s *api.DBTProjectSpec) { s.Name = "OTHER" },
		"database": func(s *api.DBTProjectSpec) { *s.DatabaseName = "OTHER" },
		"schema":   func(s *api.DBTProjectSpec) { *s.SchemaName = "OTHER" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := project.DeepCopy()
			change(&changed.Spec)
			err := k8sClient.Update(ctx, changed, client.DryRunAll, client.FieldValidation(metav1.FieldValidationStrict))
			require.Truef(t, apierrors.IsInvalid(err), "expected immutable field, got %v", err)
		})
	}
}
