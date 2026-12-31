//go:build integration

package integration

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	extclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"
)

// Use an isolated group so the old default can never affect running controllers.
// Model only the policy change on a copy of the actual generated Database API.
func TestRetentionUpgrade(t *testing.T) {
	raw, err := os.ReadFile("../../config/crd/bases/snowplane.hupe1980.github.io_databases.yaml")
	require.NoError(t, err)
	var crd ext.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(raw, &crd))
	crd.Spec.Group = "retention.snowplane.test"
	crd.Name = crd.Spec.Names.Plural + "." + crd.Spec.Group
	old := crd.DeepCopy()
	spec := old.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"]
	policy := spec.Properties["deletionPolicy"]
	policy.Default = &ext.JSON{Raw: []byte(`"Delete"`)}
	spec.Properties["deletionPolicy"] = policy
	spec.XValidations = slices.DeleteFunc(spec.XValidations, func(rule ext.ValidationRule) bool { return strings.Contains(rule.Rule, "self.deletionPolicy") })
	old.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"] = spec
	extensions, err := extclient.NewForConfig(testEnv.Config)
	require.NoError(t, err)
	definitions := extensions.ApiextensionsV1().CustomResourceDefinitions()
	_, err = definitions.Create(ctx, old, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, definitions.Delete(ctx, crd.Name, metav1.DeleteOptions{})) })
	dc, err := dynamic.NewForConfig(testEnv.Config)
	require.NoError(t, err)
	gvr := schema.GroupVersionResource{Group: crd.Spec.Group, Version: crd.Spec.Versions[0].Name, Resource: crd.Spec.Names.Plural}
	resources := dc.Resource(gvr).Namespace(testNamespace)
	input := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvr.GroupVersion().String(), "kind": "Database",
		"metadata": map[string]any{"name": "old-default"},
		"spec":     map[string]any{"name": "ORDERS", "providerRef": map[string]any{"name": "default"}},
	}}
	var current *unstructured.Unstructured
	require.Eventually(t, func() bool {
		current, err = resources.Create(ctx, input, metav1.CreateOptions{})
		return err == nil
	}, defaultTimeout, defaultInterval)
	check := func(o *unstructured.Unstructured, want string) {
		t.Helper()
		value, present, err := unstructured.NestedString(o.Object, "spec", "deletionPolicy")
		require.NoError(t, err)
		require.True(t, present)
		require.Equal(t, want, value)
	}
	check(current, "Delete")
	// The documented pre-upgrade edit must survive installation of the new CRD.
	require.NoError(t, unstructured.SetNestedField(current.Object, "Orphan", "spec", "deletionPolicy"))
	_, err = resources.Update(ctx, current, metav1.UpdateOptions{})
	require.NoError(t, err)
	installed, err := definitions.Get(ctx, crd.Name, metav1.GetOptions{})
	require.NoError(t, err)
	installed.Spec = crd.Spec
	_, err = definitions.Update(ctx, installed, metav1.UpdateOptions{})
	require.NoError(t, err)
	input.SetName("new-default")
	dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
	require.Eventually(t, func() bool {
		fresh, err := resources.Create(ctx, input, dry)
		if err != nil {
			return false
		}
		got, _, _ := unstructured.NestedString(fresh.Object, "spec", "deletionPolicy")
		return got == "Orphan"
	}, defaultTimeout, defaultInterval)
	current, err = resources.Get(ctx, "old-default", metav1.GetOptions{})
	require.NoError(t, err)
	check(current, "Orphan")
	require.NoError(t, unstructured.SetNestedField(input.Object, "Delete", "spec", "deletionPolicy"))
	_, err = resources.Create(ctx, input, dry)
	require.True(t, apierrors.IsInvalid(err))
	require.NoError(t, resources.Delete(ctx, current.GetName(), metav1.DeleteOptions{}))
}
