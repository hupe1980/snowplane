package providerconfig

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/sharding"
)

func TestProviderProbesOnlyOnOwnerAndEvictsOnOtherShards(t *testing.T) {
	t.Parallel()
	pc, secret := newTestPC("sharded"), newTestSecret()
	req := reconcileReq(pc.Name)
	pings := 0
	r, factory, _ := newTestReconciler(func(context.Context, clientfactory.SnowflakeClient) error {
		pings++
		return nil
	}, pc, secret)
	defer factory.Close()

	for i := range 3 {
		shard := sharding.NewPredicate(sharding.Options{ShardCount: 3, ShardID: i})
		key := req.String()
		_, err := factory.GetOrCreate(t.Context(), key, "cached", mustBuildConfig(t, pc, secret))
		require.NoError(t, err)
		require.True(t, factory.HasStaleHash(key, "different"))
		before := pings
		result, err := r.routeRequests(shard).Reconcile(t.Context(), req)
		require.NoError(t, err)
		if sharding.OwnsRequest(shard, req) {
			require.Equal(t, before+1, pings)
			require.Positive(t, result.RequeueAfter)
		} else {
			require.Equal(t, before, pings)
			require.True(t, result.IsZero())
			require.False(t, factory.HasStaleHash(key, "different"))
		}
	}
	require.Equal(t, 1, pings)
}

func TestProviderWatchUsesQualifiedReference(t *testing.T) {
	t.Parallel()
	first := &v1alpha1.Database{}
	first.Namespace, first.Name = "tenant", "local"
	first.Spec.ProviderRef = v1alpha1.ProviderReference{Name: "provider"}
	second := first.DeepCopy()
	second.Name = "cross-namespace"
	second.Spec.ProviderRef.Namespace = "platform"
	r, factory, _ := newTestReconciler(nil, first, second)
	defer factory.Close()
	mapProvider := refresolver.MapByFieldIndex(r.client,
		func() client.ObjectList { return &v1alpha1.DatabaseList{} },
		refresolver.ProviderRefIndex, "listing databases for provider watch")
	pc := newTestPC("provider")
	for _, tc := range []struct {
		namespace string
		child     *v1alpha1.Database
	}{{"tenant", first}, {"platform", second}} {
		pc.Namespace = tc.namespace
		require.Equal(t, []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(tc.child)}}, mapProvider(t.Context(), pc))
	}
}
