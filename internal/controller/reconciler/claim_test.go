package reconciler

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/testutil"
)

func TestClaimRace(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).Build()
	s := claimStore{"controller", c, c}
	ctx := t.Context()
	target := &api.ResourceBinding{Account: "TEST", Region: "us-east-1", Identifier: "MyDb"}
	key := claimName("Database", target)
	require.Equal(t, key, claimName("SharedDatabase", target))
	target.Account = "test"
	require.Equal(t, key, claimName("Database", target))
	target.Account = "PROD"
	require.NotEqual(t, key, claimName("Database", target))
	type result struct {
		id  types.UID
		err error
	}
	ch := make(chan result, 2)
	for _, uid := range []types.UID{"one", "two"} {
		go func() { ch <- result{uid, s.acquire(ctx, key, uid)} }()
	}
	a, b := <-ch, <-ch
	if a.err != nil {
		a, b = b, a
	}
	require.NoError(t, a.err)
	require.ErrorIs(t, b.err, errClaimConflict)
	require.NoError(t, s.acquire(ctx, key, a.id))
	require.NoError(t, s.release(ctx, key, b.id))
	_, err := s.owned(ctx, key, a.id)
	require.NoError(t, err)
	require.NoError(t, s.release(ctx, key, a.id))
	require.NoError(t, s.acquire(ctx, key, b.id))
	require.NoError(t, s.release(ctx, key, a.id))
	_, err = s.owned(ctx, key, b.id)
	require.NoError(t, err)
}

func TestDispatchRevocation(t *testing.T) {
	for _, phase := range []api.BindingPhase{api.BindingExecuting, api.BindingReverting} {
		t.Run(string(phase), func(t *testing.T) {
			obj := &api.Warehouse{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team", UID: "one", Generation: 3}}
			previous := api.ResourceBinding{Phase: api.BindingManaged, Account: "ACCOUNT", Region: "REGION", Identifier: "WH", AttemptGeneration: 2}
			obj.Status.Binding = previous.DeepCopy()
			c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).WithStatusSubresource(obj).WithObjects(obj).Build()
			key := client.ObjectKeyFromObject(obj)
			require.NoError(t, c.Get(t.Context(), key, obj))
			r := GenericReconciler[*api.Warehouse, any, any]{Client: c, GVK: api.GroupVersion.WithKind("Warehouse"), claims: &claimStore{"controller", c, c}}
			lease := claimName(r.GVK.Kind, &previous)
			require.NoError(t, r.claims.acquire(t.Context(), lease, obj.UID))
			denied := errors.New("policy revoked")
			// Revoke while persisting intent. The authorization read must see
			// the new resource version, without another attempt or lease release.
			ctx := refresolver.WithBoundary(t.Context(), c, api.ProviderIdentity{}, "", func(ctx context.Context, reader client.Reader) error {
				var saved api.Warehouse
				require.NoError(t, reader.Get(ctx, key, &saved))
				require.Equal(t, phase, saved.Status.Binding.Phase)
				require.Equal(t, obj.Generation, saved.Status.Binding.AttemptGeneration)
				return denied
			})
			require.ErrorIs(t, r.beginManagedWrite(ctx, obj, phase), denied)
			var saved api.Warehouse
			require.NoError(t, c.Get(ctx, key, &saved))
			require.Equal(t, &previous, saved.Status.Binding)
			_, err := r.claims.owned(ctx, lease, obj.UID)
			require.NoError(t, err)
		})
	}
}
