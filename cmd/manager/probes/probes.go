// Package probes reports replica startup, local serving and shutdown.
package probes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"

	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
)

// Keep the registration boundary independent of credential and client access.
type registrar interface {
	Add(manager.Runnable) error
	AddHealthzCheck(string, healthz.Checker) error
	AddReadyzCheck(string, healthz.Checker) error
	GetWebhookServer() webhook.Server
}

// Register installs process liveness and local readiness. shutdown must be
// the same signal context passed to Manager.Start so draining takes effect
// immediately, even before the manager stops its runnables.
func Register(shutdown context.Context, mgr registrar, admission bool) error {
	cache := &cacheLatch{}
	if err := mgr.Add(cache); err != nil {
		return fmt.Errorf("register cache startup latch: %w", err)
	}

	var listener healthz.Checker
	if admission {
		listener = mgr.GetWebhookServer().StartedChecker()
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("register liveness check: %w", err)
	}
	return mgr.AddReadyzCheck("local", func(r *http.Request) error {
		// The individual /readyz/local endpoint includes the returned error.
		// Never forward listener, context or upstream error text.
		if shutdown.Err() != nil {
			return errDraining
		}
		if !cache.synced.Load() {
			return errCacheStarting
		}
		if listener != nil {
			err := listener(r)
			if shutdown.Err() != nil {
				return errDraining
			}
			if err != nil {
				return errListenerUnavailable
			}
		}
		return nil
	})
}

var (
	errCacheStarting       = errors.New("CacheStarting")
	errListenerUnavailable = errors.New("ListenerUnavailable")
	errDraining            = errors.New("Draining")
)

// Controller-runtime starts non-election runnables after synchronizing the
// initial cache on every replica. Standbys can serve admission requests.
type cacheLatch struct{ synced atomic.Bool }

func (*cacheLatch) NeedLeaderElection() bool { return false }

func (c *cacheLatch) Start(ctx context.Context) error {
	c.synced.Store(true)
	<-ctx.Done()
	c.synced.Store(false)
	return nil
}
