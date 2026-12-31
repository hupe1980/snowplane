//go:build integration

package integration

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	coordination "k8s.io/api/coordination/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/database"
	"github.com/hupe1980/snowplane/internal/controller/providerconfig"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

const peerNamespace = "lease-peer"

// Two independently cached controllers must agree even if the second
// provider sees no object and the first owner's lookup label is gone.
func TestManagedClaimsAcrossManagers(t *testing.T) {
	resetMocks()
	require.NoError(t, k8sClient.Create(ctx, &core.Namespace{ObjectMeta: metav1.ObjectMeta{Name: peerNamespace}}))
	pc := testutil.NewTestPC(peerNamespace)
	require.NoError(t, k8sClient.Create(ctx, pc))
	require.NoError(t, k8sClient.Create(ctx, testutil.NewTestSecret(peerNamespace)))
	setTestCredentialVersion(pc)
	pc.Status.Identity = &api.ProviderIdentity{Account: "acct", Region: "us-east-1"}
	conditions.SetReady(pc, "verified")
	pc.Status.ObservedGeneration = pc.Generation
	require.NoError(t, k8sClient.Status().Update(ctx, pc))

	mgr, err := ctrl.NewManager(testEnv.Config, ctrl.Options{
		Scheme: k8sClient.Scheme(), Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
		Controller: config.Controller{SkipNameValidation: testutil.Ptr(true)},
		Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{peerNamespace: {}}},
	})
	require.NoError(t, err)
	require.NoError(t, providerconfig.IndexProviderReferences(ctx, mgr.GetFieldIndexer()))
	factory := clientfactory.NewTestClientFactoryWithFn(func(context.Context, sf.Config) (clientfactory.SnowflakeClient, error) {
		return &verifiedTestClient{}, nil
	})
	defer factory.Close()
	peer := &mockDatabaseService{}
	r := database.NewReconcilerWithServiceFactory(mgr.GetClient(), factory, record.NewFakeRecorder(64), ratelimit.New(ratelimit.Options{}), func(context.Context, database.SnowflakeClient, string) (database.Service, func(context.Context), error) {
		return peer, nil, nil
	})
	require.NoError(t, r.Setup(reconciler.SetupConfig{Manager: mgr, ClaimNamespace: testNamespace, RequeueInterval: time.Second, AlphaEnabled: true, MaxConcurrentReconciles: 1}))
	run, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- mgr.Start(run) }()
	defer func() { stop(); require.NoError(t, <-done) }()
	for _, tc := range []struct {
		name             string
		peerFirst, adopt bool
	}{
		{"owner-local", false, false}, {"owner-peer", true, false}, {"adopt-local", false, true}, {"adopt-peer", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			for _, svc := range []*mockDatabaseService{dbMockSvc, peer} {
				var visible atomic.Bool
				visible.Store(tc.adopt)
				svc.SetObserve(func(_ context.Context, id sf.AccountObjectIdentifier) (*sf.DatabaseObservation, error) {
					if visible.Load() {
						return databaseObservation(id.Name(), "", "SYSADMIN"), nil
					}
					return &sf.DatabaseObservation{}, nil
				})
				svc.SetCreate(func(context.Context, sf.CreateDatabaseOptions) error { writes.Add(1); visible.Store(true); return nil })
				svc.SetAlter(func(context.Context, sf.AlterDatabaseOptions) error { writes.Add(1); return nil })
			}
			winner := newTestDatabase(tc.name, "CLAIMED")
			loser := newTestDatabase(tc.name, "CLAIMED")
			loser.Namespace = peerNamespace
			if tc.peerFirst {
				winner, loser = loser, winner
			}
			if tc.adopt {
				winner.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt
				loser.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt
			}
			createReadyParent(t, winner)
			require.NotNil(t, winner.Status.Binding)
			before := winner.DeepCopy()
			delete(winner.Labels, api.LabelExternalNameHash)
			require.NoError(t, k8sClient.Patch(ctx, winner, client.MergeFrom(before)))
			require.NoError(t, k8sClient.Create(ctx, loser))
			key := client.ObjectKeyFromObject(loser)
			require.Eventually(t, func() bool {
				if k8sClient.Get(ctx, key, loser) != nil {
					return false
				}
				c := conditions.Get(loser, api.TypeReady)
				return c != nil && c.Reason == api.ReasonConflictDetected
			}, defaultTimeout, defaultInterval)
			require.Nil(t, loser.Status.Binding)
			require.NoError(t, k8sClient.Delete(ctx, loser))
			require.Eventually(t, func() bool { return isDeleted(key, loser) }, defaultTimeout, defaultInterval)
			var leases coordination.LeaseList
			require.NoError(t, k8sClient.List(ctx, &leases, client.InNamespace(testNamespace)))
			found := false
			for _, lease := range leases.Items {
				if h := lease.Spec.HolderIdentity; h != nil && *h == string(winner.UID) {
					found = true
				}
			}
			require.True(t, found)
			if tc.adopt {
				require.Zero(t, writes.Load())
			} else {
				require.Equal(t, int32(1), writes.Load())
			}
		})
	}
}
