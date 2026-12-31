package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/hupe1980/snowplane/cmd/manager/probes"

	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
)

const probeCanary = "simulated-upstream-secret-canary"

type providerCounters struct {
	connects atomic.Int64
	pings    atomic.Int64
	queries  atomic.Int64
	stats    atomic.Int64
}

type countingClient struct {
	clientfactory.SnowflakeClient
	counts *providerCounters
}

func (c *countingClient) Close() error { return nil }

func (c *countingClient) Ping(context.Context) error {
	c.counts.pings.Add(1)
	return errors.New(probeCanary)
}

func (c *countingClient) Stats() sql.DBStats {
	c.counts.stats.Add(1)
	return sql.DBStats{}
}

func (c *countingClient) Exec(context.Context, string, ...any) (sql.Result, error) {
	c.counts.queries.Add(1)
	return nil, errors.New(probeCanary)
}

func (c *countingClient) Query(context.Context, string, ...any) (*sql.Rows, error) {
	c.counts.queries.Add(1)
	return nil, errors.New(probeCanary)
}

func (c *countingClient) QueryRow(context.Context, string, ...any) *snowflake.Row {
	c.counts.queries.Add(1)
	return snowflake.NewErrorRow(errors.New(probeCanary))
}

func warmProviders(t testing.TB, count int) (*clientfactory.ClientFactory, *providerCounters) {
	t.Helper()
	counters := &providerCounters{}
	f := clientfactory.NewTestClientFactoryWithFn(func(context.Context, snowflake.Config) (clientfactory.SnowflakeClient, error) {
		counters.connects.Add(1)
		return &countingClient{counts: counters}, nil
	})
	t.Cleanup(f.Close)
	for i := range count {
		_, err := f.GetOrCreate(t.Context(), fmt.Sprintf("tenant-canary/provider-%d", i), "hash", snowflake.Config{Role: "role-canary"})
		require.NoError(t, err)
	}
	require.Equal(t, int64(count), counters.connects.Swap(0))
	return f, counters
}

// The registrar exposes no cache, Kubernetes client, secret reader or driver.
// Tests hold Start until the hypothetical manager finishes its initial list.
type probeHarness struct {
	startup     manager.Runnable
	live, ready healthz.Handler
	serverCalls int
	server      *localServer
}

type localServer struct {
	webhook.Server
	check healthz.Checker
}

func (s *localServer) StartedChecker() healthz.Checker { return s.check }

func (h *probeHarness) Add(r manager.Runnable) error {
	h.startup = r
	return nil
}

func (h *probeHarness) GetWebhookServer() webhook.Server {
	h.serverCalls++
	return h.server
}

func (h *probeHarness) AddHealthzCheck(name string, check healthz.Checker) error {
	h.live.Checks = map[string]healthz.Checker{name: check}
	return nil
}

func (h *probeHarness) AddReadyzCheck(name string, check healthz.Checker) error {
	h.ready.Checks = map[string]healthz.Checker{name: check}
	return nil
}

func newProbes(t testing.TB, listener healthz.Checker) (*probeHarness, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	h := &probeHarness{server: &localServer{check: listener}}
	require.NoError(t, probes.Register(ctx, h, listener != nil))
	require.False(t, h.startup.(manager.LeaderElectionRunnable).NeedLeaderElection())
	return h, cancel
}

func (h *probeHarness) start(t testing.TB) {
	t.Helper()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { done <- h.startup.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	require.Eventually(t, func() bool {
		err := h.ready.Checks["local"](nil)
		return err == nil || err.Error() != "CacheStarting"
	}, 5*time.Second, time.Millisecond)
}

func (h *probeHarness) request(path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if strings.HasPrefix(path, "/healthz") {
		http.StripPrefix("/healthz", &h.live).ServeHTTP(w, r)
	} else {
		http.StripPrefix("/readyz", &h.ready).ServeHTTP(w, r)
	}
	return w
}

func (h *probeHarness) expect(t *testing.T, reason string) {
	t.Helper()
	status := http.StatusOK
	if reason != "" {
		status = http.StatusInternalServerError
	}
	for _, path := range []string{"/readyz", "/readyz?verbose", "/readyz/local", "/healthz", "/healthz?verbose"} {
		resp := h.request(path)
		want := status
		if strings.HasPrefix(path, "/healthz") {
			want = http.StatusOK
		}
		require.Equal(t, want, resp.Code, path)
		body := resp.Body.String()
		if path == "/readyz/local" && reason != "" {
			require.Equal(t, "internal server error: "+reason+"\n", body)
		}
		for _, marker := range []string{probeCanary, "tenant-canary", "role-canary", "upstream-detail"} {
			require.NotContains(t, body, marker, path)
		}
	}
}

func TestReadinessSynchronizedStandby(t *testing.T) {
	h, drain := newProbes(t, nil)
	h.expect(t, "CacheStarting")
	h.start(t)
	h.expect(t, "")
	drain()
	h.expect(t, "Draining")
	require.Zero(t, h.serverCalls)
}

func TestReadinessListenerLifecycleAndRedaction(t *testing.T) {
	var serving bool
	calls := 0
	h, drain := newProbes(t, func(*http.Request) error {
		calls++
		if !serving {
			return errors.New("upstream-detail tenant-canary role-canary " + probeCanary)
		}
		return nil
	})
	h.expect(t, "CacheStarting")
	require.Zero(t, calls)
	h.start(t)
	h.expect(t, "ListenerUnavailable")
	serving = true
	h.expect(t, "")
	serving = false
	h.expect(t, "ListenerUnavailable")
	before := calls
	drain()
	h.expect(t, "Draining")
	require.Equal(t, before, calls)
	require.Equal(t, 1, h.serverCalls)
}

func TestReadinessDrainPrecedence(t *testing.T) {
	h, drain := newProbes(t, nil)
	drain()
	h.expect(t, "Draining")

	var stop context.CancelFunc
	h, stop = newProbes(t, func(*http.Request) error {
		stop()
		return errors.New("listener closed")
	})
	h.start(t)
	h.expect(t, "Draining")
}

func TestReadinessDoesNoProviderWork(t *testing.T) {
	for _, count := range []int{0, 1, 100} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f, c := warmProviders(t, count)
			// Positive control. A sweep visiting the cache invokes Stats once per client.
			f.CollectDBStats()
			require.Equal(t, int64(count), c.stats.Swap(0))
			h, _ := newProbes(t, nil)
			h.start(t)
			var wg sync.WaitGroup
			start := make(chan struct{})
			var failures atomic.Int64
			for range 100 {
				wg.Go(func() {
					<-start
					for _, path := range []string{"/readyz", "/readyz?verbose", "/readyz/local", "/healthz", "/healthz?verbose"} {
						resp := h.request(path)
						if resp.Code != http.StatusOK || strings.Contains(resp.Body.String(), probeCanary) {
							failures.Add(1)
						}
					}
				})
			}
			close(start)
			wg.Wait()
			require.Zero(t, failures.Load())
			require.Zero(t, c.connects.Load())
			require.Zero(t, c.pings.Load())
			require.Zero(t, c.queries.Load())
			require.Zero(t, c.stats.Load())
		})
	}
}

func BenchmarkReadyz(b *testing.B) {
	for _, count := range []int{0, 1, 100} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			_, c := warmProviders(b, count)
			h, _ := newProbes(b, nil)
			h.start(b)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if resp := h.request("/readyz"); resp.Code != http.StatusOK {
						b.Errorf("unexpected readiness code %d", resp.Code)
					}
				}
			})
			b.StopTimer()
			b.ReportMetric(float64(c.pings.Load()), "pings")
			require.Zero(b, c.connects.Load()+c.pings.Load()+c.queries.Load()+c.stats.Load())
		})
	}
}
