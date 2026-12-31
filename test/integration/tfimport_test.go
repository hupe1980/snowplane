//go:build integration && (darwin || linux)

package integration

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// Run the CLI so admission receives the actual YAML emitted to the user.
func TestTFImportAdmission(t *testing.T) {
	if os.Getenv("USE_EXISTING_CLUSTER") == "true" {
		t.Skip("requires isolated envtest")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dest := filepath.Join(dir, "bundle")
	cmd := exec.CommandContext(t.Context(), "go", "run", "-mod=readonly", "../../cmd/tfimport",
		"-state", "../../cmd/tfimport/testdata/handoff.tfstate.json", "-out", dest, "-namespace", testNamespace, "-provider", "default-pc")
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	f, err := os.Open(filepath.Join(dest, "manifests.yaml"))
	require.NoError(t, err)
	defer f.Close()

	decode := yaml.NewYAMLOrJSONDecoder(f, 4096)
	count := 0
	var grants []*api.GrantPrivilegesToAccountRole
	for {
		var obj unstructured.Unstructured
		err := decode.Decode(&obj)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		original := obj.DeepCopy()
		require.NoError(t, k8sClient.Create(ctx, &obj, client.DryRunAll, client.FieldValidation(metav1.FieldValidationStrict)))
		count++
		if original.GetKind() == "GrantPrivilegesToAccountRole" {
			g := &api.GrantPrivilegesToAccountRole{}
			require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(original.Object, g))
			grants = append(grants, g)
		}
	}
	require.Equal(t, 5, count)
	require.Len(t, grants, 2)
	// Observe a present grant and an absent grant, then delete their CRs.
	// Neither path may mutate privileges, even when a grant is missing.
	resetMocks()
	var writes atomic.Int32
	grantMockSvc.SetGrant(func(context.Context, snowflake.CreateGrantOptions) error { writes.Add(1); return nil })
	grantMockSvc.SetRevoke(func(context.Context, snowflake.RevokeGrantOptions) error { writes.Add(1); return nil })
	grantMockSvc.SetObserve(func(_ context.Context, id snowflake.GrantIdentifier) (*snowflake.GrantObservation, error) {
		if id.Privilege == "USAGE" {
			return grantObservation("USAGE", "DATABASE", "Team DB", "ROLE", "ANALYST", false), nil
		}
		return &snowflake.GrantObservation{Exists: false}, nil
	})
	for _, grant := range grants {
		require.NoError(t, k8sClient.Create(ctx, grant))
		key := client.ObjectKeyFromObject(grant)
		var current api.GrantPrivilegesToAccountRole
		require.Eventually(t, func() bool {
			return k8sClient.Get(ctx, key, &current) == nil && conditions.IsTrue(&current, api.TypeSynced)
		}, defaultTimeout, defaultInterval)
		assert.Nil(t, current.Status.Binding)
		assert.Equal(t, current.Spec.Privilege == "USAGE", conditions.IsTrue(&current, api.TypeReady))
		require.NoError(t, k8sClient.Delete(ctx, grant))
		require.Eventually(t, func() bool { return isDeleted(key, &current) }, defaultTimeout, defaultInterval)
	}
	assert.Zero(t, writes.Load())
}
