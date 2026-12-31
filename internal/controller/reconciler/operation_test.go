package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/testutil"
)

func TestOperationInventory(t *testing.T) {
	scheme := testutil.TestScheme()
	counts := map[operationClass]int{}
	for kind := range scheme.KnownTypes(api.GroupVersion) {
		obj, err := scheme.New(api.GroupVersion.WithKind(kind))
		require.NoError(t, err)
		if resource, ok := obj.(ManagedResource); ok {
			mode := operationFor(resource)
			require.NotEqual(t, unknownOperation, mode, kind)
			counts[mode]++
		}
	}
	require.Equal(t, map[operationClass]int{parentOperation: 4, relationshipOperation: 11, statementOperation: 1, observationOnly: 1, namedOperation: 70}, counts)
	type unreviewed struct{ *api.Warehouse }
	require.Equal(t, unknownOperation, operationFor(&unreviewed{}))
}
