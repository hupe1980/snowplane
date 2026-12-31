//go:build integration

package integration

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
)

func sampleNamespace(t *testing.T) string {
	t.Helper()
	return ensureTestNamespace(t, "snowplane-system")
}

func ensureTestNamespace(t *testing.T, name string) string {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := k8sClient.Create(ctx, ns); !apierrors.IsAlreadyExists(err) {
		require.NoError(t, err)
	}
	return ns.Name
}

// TestSampleAdmission submits the actual YAML to envtest. Decoding into typed
// structs would discard unknown fields before strict API validation can see them.
// Dry-run admission exercises the installed CRDs and CEL without running SQL.
func TestSampleAdmission(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "config", "samples", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	ns := sampleNamespace(t)

	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			expectedNS, expectedProvider := ns, "default"
			local := filepath.Base(file) == "local-team.yaml"
			delegated := filepath.Base(file) == "delegated-team.yaml"
			if delegated {
				expectedProvider = "orders"
				ensureTestNamespace(t, "orders")
				ensureTestNamespace(t, "platform")
			}
			if local {
				expectedNS, expectedProvider = ensureTestNamespace(t, "orders-test"), "orders-local"
			}
			f, err := os.Open(file)
			require.NoError(t, err)
			defer f.Close()

			decode := yaml.NewYAMLOrJSONDecoder(f, 4096)
			count := 0
			for {
				var obj unstructured.Unstructured
				err := decode.Decode(&obj)
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err)
				if len(obj.Object) == 0 {
					continue
				}
				count++
				// Kubernetes accepts arbitrary annotations, including obsolete
				// names that silently change adoption and drift behavior.
				for _, key := range []string{"adoption-policy", "drift-policy", "use-create-or-alter"} {
					assert.NotContains(t, obj.GetAnnotations(), snowplanev1alpha1.GroupVersion.Group+"/"+key,
						"use spec.managementPolicies")
				}
				if delegated {
					expectedNS = "platform"
					if obj.GetKind() == "Schema" {
						expectedNS = "orders"
					}
				}
				assert.Equal(t, expectedNS, obj.GetNamespace())
				require.NoError(t, k8sClient.Create(ctx, &obj, client.DryRunAll, client.FieldValidation(metav1.FieldValidationStrict)),
					"document %d (%s/%s)", count, obj.GetKind(), obj.GetName())

				// Hand the defaulted response to the same validators as reconciliation.
				resource, err := k8sClient.Scheme().New(obj.GroupVersionKind())
				require.NoError(t, err)
				require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, resource))
				switch sample := resource.(type) {
				case *corev1.Secret:
					assert.Equal(t, "snowflake-credentials", sample.Name)
				case *snowplanev1alpha1.ProviderConfig:
					assert.Equal(t, expectedProvider, sample.Name)
					assert.NoError(t, sample.Spec.Validate())
					if delegated {
						require.NotNil(t, sample.Spec.Delegation)
						require.Equal(t, "product", sample.Spec.Delegation.DatabaseRef)
						require.Equal(t, []string{"orders"}, sample.Spec.AllowedNamespaces)
						require.Equal(t, []string{"platform"}, sample.Spec.AllowedRefNamespaces)
						require.Equal(t, []string{"PRODUCT.ORDERS"}, sample.Spec.AllowedSchemas)
					}
				case *snowplanev1alpha1.FieldExport:
					assert.NoError(t, sample.Spec.Validate())
				case reconciler.ManagedResource:
					assert.Equal(t, expectedProvider, sample.GetProviderRef().Name)
					if local || delegated {
						require.True(t, sample.GetPaused())
						require.Equal(t, snowplanev1alpha1.DeletionPolicyOrphan, sample.GetDeletionPolicy())
					}
					if local {
						require.Empty(t, sample.GetProviderRef().Namespace)
					}
					if delegated {
						require.Equal(t, "platform", sample.GetProviderRef().Namespace)
						schema := sample.(*snowplanev1alpha1.Schema)
						require.Equal(t, "ORDERS", schema.Spec.Name)
						require.Equal(t, &snowplanev1alpha1.ObjectReference{Name: "product", Namespace: "platform"}, schema.Spec.DatabaseRef)
					}
					assert.NoError(t, sample.ValidateSpec())
				default:
					t.Fatalf("no sample checks registered for %T", sample)
				}
			}
			require.Positive(t, count)
			if local {
				require.Equal(t, 3, count)
			} else if delegated {
				require.Equal(t, 2, count)
			}
		})
	}
}
