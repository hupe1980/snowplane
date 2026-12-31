//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	v1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/cmd/manager/probes"
	"github.com/hupe1980/snowplane/internal/circuitbreaker"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/providerconfig"
	"github.com/hupe1980/snowplane/internal/metrics"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// Capture the actual manager check without allocating a fixed HTTP port.
type probeManager struct {
	ctrl.Manager
	ready healthz.Handler
}

func (m *probeManager) AddReadyzCheck(name string, check healthz.Checker) error {
	m.ready.Checks = map[string]healthz.Checker{name: check}
	return m.Manager.AddReadyzCheck(name, check)
}

type providerHealthClient struct {
	mockSnowflakeClient
	pings atomic.Int64
	fail  atomic.Bool
}

func (c *providerHealthClient) Ping(context.Context) error {
	c.pings.Add(1)
	if c.fail.Load() {
		return errors.New("provider-error-canary")
	}
	return nil
}

func TestProviderReadinessIsolation(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	// Use a dedicated namespace and cache so the suite's shared provider
	// stays untouched. Only the test controls when the two providers refresh.
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "probe-"}}
	require.NoError(t, k8sClient.Create(ctx, ns))
	require.NoError(t, k8sClient.Create(ctx, testutil.NewTestSecret(ns.Name)))
	clients := map[string]*providerHealthClient{"tenant-one": {}, "tenant-two": {}}
	for name := range clients {
		pc := testutil.NewTestPC(ns.Name)
		pc.Name, pc.Spec.Account = name, name
		require.NoError(t, k8sClient.Create(ctx, pc))
		t.Cleanup(func() { metrics.DeleteProviderConfigHealthy(ns.Name + "/" + name) })
	}

	inner, err := ctrl.NewManager(testEnv.Config, ctrl.Options{
		Scheme:  k8sClient.Scheme(),
		Cache:   cache.Options{DefaultNamespaces: map[string]cache.Config{ns.Name: {}}},
		Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)
	mgr := &probeManager{Manager: inner}
	for _, obj := range []client.Object{&v1alpha1.ProviderConfig{}, &corev1.Secret{}} {
		_, err := mgr.GetCache().GetInformer(ctx, obj, cache.BlockUntilSynced(false))
		require.NoError(t, err)
	}
	require.NoError(t, probes.Register(ctx, mgr, false))
	check := mgr.ready.Checks["local"]
	require.EqualError(t, check(nil), "CacheStarting")
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	defer func() {
		stop()
		require.NoError(t, <-done)
		require.EqualError(t, check(nil), "Draining")
	}()
	require.Eventually(t, func() bool { return check(nil) == nil }, defaultTimeout, defaultInterval)

	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, cfg snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return clients[cfg.Account], nil
	})
	defer factory.Close()
	r := providerconfig.NewReconciler(mgr.GetClient(), factory, record.NewFakeRecorder(32), ratelimit.New(ratelimit.DefaultOptions()), circuitbreaker.New(circuitbreaker.DefaultOptions()))
	refresh := func(name string, healthy bool) {
		t.Helper()
		req := testutil.ReconcileReq(name, ns.Name)
		_, err := r.Reconcile(ctx, req)
		if healthy {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "provider-error-canary")
		}
		var status v1alpha1.ProviderConfig
		require.NoError(t, k8sClient.Get(ctx, req.NamespacedName, &status))
		ready := conditions.Get(&status, v1alpha1.TypeReady)
		require.NotNil(t, ready)
		require.Equal(t, status.Generation, ready.ObservedGeneration)
		require.Equal(t, healthy, ready.Status == metav1.ConditionTrue)
		var sample dto.Metric
		require.NoError(t, metrics.ProviderConfigHealthy.WithLabelValues(req.String(), name).Write(&sample))
		require.Equal(t, healthy, sample.GetGauge().GetValue() == 1)
		// Avoid racing the next refresh against delivery of this status write.
		require.Eventually(t, func() bool {
			var cached v1alpha1.ProviderConfig
			return mgr.GetClient().Get(ctx, req.NamespacedName, &cached) == nil && cached.ResourceVersion == status.ResourceVersion
		}, defaultTimeout, defaultInterval)
	}
	refresh("tenant-one", true)
	refresh("tenant-two", true)
	clients["tenant-one"].fail.Store(true)
	refresh("tenant-one", false)

	var wg sync.WaitGroup
	var failures atomic.Int64
	for range 100 {
		wg.Go(func() {
			for _, path := range []string{"/", "/?verbose", "/local"} {
				w := httptest.NewRecorder()
				mgr.ready.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "canary") || strings.Contains(w.Body.String(), "tenant-") {
					failures.Add(1)
				}
			}
		})
	}
	refresh("tenant-two", true)
	wg.Wait()
	require.Zero(t, failures.Load())
	for _, c := range clients {
		require.Equal(t, int64(2), c.pings.Load(), "only the two scheduled refreshes may ping")
	}
}
