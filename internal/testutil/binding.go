package testutil

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

// BindManaged writes the same positive ownership record as a successful
// create. Use it for fixtures that start after the first reconcile.
func BindManaged[T interface {
	client.Object
	GetCommonStatus() *api.CommonStatus
}, I fmt.Stringer](t testing.TB, c client.Client, obj T, adapter interface{ BuildIdentifier(T) (I, error) }) {
	t.Helper()
	current := obj.DeepCopyObject().(T)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), current))
	// Resolve names exactly as a successful prior reconcile would.
	if resolver, ok := any(adapter).(interface {
		PreReconcile(context.Context, T) error
	}); ok {
		require.NoError(t, resolver.PreReconcile(t.Context(), current))
	}
	id, err := adapter.BuildIdentifier(current)
	require.NoError(t, err)
	provider := NewTestPC(obj.GetNamespace())
	current.GetCommonStatus().Binding = &api.ResourceBinding{
		Origin: "Create", OwnerUID: string(current.GetUID()), Account: provider.Spec.Account, Region: provider.Spec.Region, Identifier: id.String(), Phase: api.BindingManaged,
	}
	require.NoError(t, c.Status().Update(t.Context(), current))
}
