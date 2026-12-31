//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
)

// Exercise policy matching as well as schema validity. A misspelled API group
// installs successfully but silently leaves every SQLStatement unprotected.
func TestSQLStatementNamespacePolicy(t *testing.T) {
	if os.Getenv("USE_EXISTING_CLUSTER") == "true" {
		t.Skip("admission policy test requires an isolated envtest control plane")
	}

	sampleNamespace(t)
	dir := filepath.Join("..", "..", "config", "admission")
	f, err := os.Open(filepath.Join(dir, "sqlstatement-namespace-restriction.yaml"))
	require.NoError(t, err)
	defer f.Close()
	decode := yaml.NewYAMLOrJSONDecoder(f, 4096)
	policy := &admissionv1.ValidatingAdmissionPolicy{}
	binding := &admissionv1.ValidatingAdmissionPolicyBinding{}
	require.NoError(t, decode.Decode(policy))
	require.NoError(t, decode.Decode(binding))
	// Keep the policy isolated from other SQLStatement tests.
	label := map[string]string{"snowplane-test": "restricted"}
	binding.Spec.MatchResources = &admissionv1.MatchResources{ObjectSelector: &metav1.LabelSelector{MatchLabels: label}}
	cm := &corev1.ConfigMap{}
	b, err := os.ReadFile(filepath.Join(dir, "sqlstatement-namespace-allowlist-sample.yaml"))
	require.NoError(t, err)
	require.NoError(t, yaml.UnmarshalStrict(b, cm))
	for _, resource := range []client.Object{cm, policy, binding} {
		require.NoError(t, k8sClient.Create(ctx, resource))
		t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, resource)) })
	}

	stmt := &snowplanev1alpha1.SQLStatement{
		ObjectMeta: metav1.ObjectMeta{Name: "check-policy", Namespace: testNamespace, Labels: label},
		Spec: snowplanev1alpha1.SQLStatementSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default"},
				Paused:      true,
			},
			Execute: "SELECT 1",
		},
	}
	denied := func(err error) bool {
		return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "SQLStatement requires a namespace")
	}
	require.Eventually(t, func() bool {
		return denied(k8sClient.Create(ctx, stmt.DeepCopy(), client.DryRunAll))
	}, 15*time.Second, 100*time.Millisecond)
	cm.Data["allowedNamespaces"] = "other, " + testNamespace
	require.NoError(t, k8sClient.Update(ctx, cm))
	require.Eventually(t, func() bool {
		return k8sClient.Create(ctx, stmt.DeepCopy(), client.DryRunAll) == nil
	}, 15*time.Second, 100*time.Millisecond)

	// A paused resource lets us check UPDATE without starting external work.
	require.NoError(t, k8sClient.Create(ctx, stmt))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, stmt)) })
	cm.Data["allowedNamespaces"] = "other"
	require.NoError(t, k8sClient.Update(ctx, cm))
	unpaused := stmt.DeepCopy()
	unpaused.Spec.Paused = false
	require.Eventually(t, func() bool {
		return denied(k8sClient.Patch(ctx, unpaused.DeepCopy(), client.MergeFrom(stmt), client.DryRunAll))
	}, 15*time.Second, 100*time.Millisecond)

	// A finalizer update remains possible after the namespace is removed.
	metadataOnly := stmt.DeepCopy()
	metadataOnly.Finalizers = []string{"snowplane.hupe1980.github.io/test"}
	require.NoError(t, k8sClient.Patch(ctx, metadataOnly, client.MergeFrom(stmt), client.DryRunAll))
}
