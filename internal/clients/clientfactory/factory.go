// Package clientfactory manages cached Snowflake client instances keyed by provider name.
package clientfactory

import (
	"container/list"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/metrics"
)

// SnowflakeClient is the interface used by reconcilers for Snowflake operations.
// It combines health-check, lifecycle, SQL execution, and role-switching methods.
type SnowflakeClient interface {
	Ping(ctx context.Context) error
	Close() error

	// Embed SQL execution methods so resource clients can use the same
	// interface without needing a concrete *snowflake.Client.
	snowflake.SQLExecutor

	// WithRole pins a connection, switches to the given role, and returns a
	// scoped *Client plus a cleanup function that restores the original role.
	WithRole(ctx context.Context, role string) (*snowflake.Client, func(context.Context), error)
}

// StatsProvider is an optional interface implemented by Snowflake clients
// that expose sql.DB connection pool statistics.
type StatsProvider interface {
	Stats() sql.DBStats
}

// ClientFactory creates and caches Snowflake clients keyed by a provider name
// and a config hash. When the hash changes, the old client is closed and a new
// one is created. An optional MaxSize limits the number of cached clients; when
// exceeded the least-recently-used client is evicted.
//
// An optional IdleTTL causes clients unused for longer than the TTL to be
// closed and recreated on the next GetOrCreate call. This prevents holding
// stale TCP connections or expired tokens indefinitely.
//
// LRU tracking uses container/list (doubly-linked list) with a map of
// provider→*list.Element for O(1) touch, remove, and eviction operations.
//
// Concurrent misses share a single pending request per provider and config.
// Only the current request can publish. Rotation, eviction and shutdown
// invalidate earlier requests even when their constructors are still running.
type ClientFactory struct {
	mu           sync.RWMutex
	clients      map[string]*list.Element // provider → *list.Element (value is lruEntry)
	lruOrder     *list.List               // front = LRU (oldest), back = MRU (newest)
	newFn        func(ctx context.Context, cfg snowflake.Config) (SnowflakeClient, error)
	maxSize      int           // 0 = unlimited
	idleTTL      time.Duration // 0 = disabled (default)
	pending      map[string]*construction
	closed       bool
	allowedRoles map[string]bool

	// logger for non-critical warnings (e.g. Close errors during eviction).
	// Defaults to slog.Default() if not set.
	logger *slog.Logger
}

// The pointer identifies a single request, including across A → B → A rotations.
// Closing done publishes the result to all waiters.
type construction struct {
	hash   string
	done   chan struct{}
	cancel context.CancelFunc
	client SnowflakeClient
	err    error
}

// lruEntry is the value stored in each list.Element.
type lruEntry struct {
	provider string
	cached   cachedClient
}

type cachedClient struct {
	client     SnowflakeClient
	hash       string
	lastAccess time.Time
}

// NewClientFactory creates a new ClientFactory with the default constructor.
// Use WithMaxSize to set an upper bound on cached clients.
func NewClientFactory() *ClientFactory {
	return &ClientFactory{
		clients:  make(map[string]*list.Element),
		pending:  make(map[string]*construction),
		lruOrder: list.New(),
		newFn: func(_ context.Context, cfg snowflake.Config) (SnowflakeClient, error) {
			return snowflake.NewClient(cfg)
		},
		logger: slog.Default(),
	}
}

// WithAllowedRoles sets the operator's uppercase role allowlist at startup.
func (f *ClientFactory) WithAllowedRoles(roles map[string]bool) *ClientFactory {
	f.allowedRoles = maps.Clone(roles)
	return f
}

// ResolveRole returns the exact role to send to Snowflake. The allowlist is
// case-insensitive, but USE ROLE quotes its argument. Use the approved
// spelling so that a differently cased quoted role cannot be substituted.
func (f *ClientFactory) ResolveRole(role string) (string, error) {
	if len(f.allowedRoles) == 0 {
		return role, nil
	}
	if role == "" {
		return "", errors.New("spec.role is required when the operator restricts allowed roles")
	}
	canonical := strings.ToUpper(role)
	if !f.allowedRoles[canonical] {
		return "", fmt.Errorf("role %q is not in the allowed roles list", role)
	}
	return canonical, nil
}

// WithMaxSize sets the maximum number of cached clients. When exceeded,
// the least-recently-used client is evicted. 0 = unlimited (default).
func (f *ClientFactory) WithMaxSize(n int) *ClientFactory {
	f.maxSize = n
	return f
}

// WithIdleTTL sets the idle time-to-live for cached clients. Clients not
// accessed within this duration are closed and recreated on the next request.
// 0 = disabled (default, clients live until config changes or LRU eviction).
func (f *ClientFactory) WithIdleTTL(d time.Duration) *ClientFactory {
	f.idleTTL = d
	return f
}

// WithLogger sets a custom logger for non-critical warnings (e.g. Close errors
// during eviction). Defaults to slog.Default().
func (f *ClientFactory) WithLogger(l *slog.Logger) *ClientFactory {
	f.logger = l
	return f
}

// NewTestClientFactoryWithFn creates a ClientFactory with a custom constructor for testing.
func NewTestClientFactoryWithFn(fn func(ctx context.Context, cfg snowflake.Config) (SnowflakeClient, error)) *ClientFactory {
	f := NewClientFactory()
	f.newFn = fn
	return f
}

// GetOrCreate returns a client for the exact provider configuration requested.
// SQL constructors and Close can block, so both run outside the cache lock.
func (f *ClientFactory) GetOrCreate(ctx context.Context, provider, hash string, cfg snowflake.Config) (SnowflakeClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, errors.New("client factory is closed")
	}

	var stale *lruEntry
	if elem := f.clients[provider]; elem != nil {
		entry := elem.Value.(*lruEntry)
		now := time.Now()
		if entry.cached.hash == hash && (f.idleTTL <= 0 || now.Sub(entry.cached.lastAccess) <= f.idleTTL) {
			entry.cached.lastAccess = now
			f.lruOrder.MoveToBack(elem)
			f.mu.Unlock()
			return entry.cached.client, nil
		}
		stale = f.removeLocked(elem)
	}

	if other := f.pending[provider]; other != nil {
		if other.hash == hash {
			f.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-other.done:
				return other.client, other.err
			}
		}
		other.cancel()
	}

	buildCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req := &construction{hash: hash, done: make(chan struct{}), cancel: cancel}
	f.pending[provider] = req
	f.mu.Unlock()

	if stale != nil {
		f.closeClient(stale.cached.client, provider, "configuration or TTL changed")
	}

	c, err := f.newFn(buildCtx, cfg)
	var victim *lruEntry
	f.mu.Lock()
	if f.pending[provider] != req {
		req.err = fmt.Errorf("provider %q invalidated during Snowflake client creation", provider)
	} else {
		delete(f.pending, provider)
		switch {
		case err != nil:
			req.err = fmt.Errorf("creating snowflake client for provider %q: %w", provider, err)
		case ctx.Err() != nil:
			req.err = ctx.Err()
		default:
			// Check capacity at publication, when all completed builds are visible.
			if f.maxSize > 0 && len(f.clients) >= f.maxSize {
				victim = f.removeLocked(f.lruOrder.Front())
			}
			f.clients[provider] = f.lruOrder.PushBack(&lruEntry{
				provider: provider,
				cached:   cachedClient{client: c, hash: hash, lastAccess: time.Now()},
			})
			metrics.ClientPoolSize.Set(float64(len(f.clients)))
			req.client = c
		}
	}
	close(req.done)
	f.mu.Unlock()

	// A failed constructor can return a typed nil through the interface.
	// Only a successful constructor transfers ownership of a client.
	if req.err != nil && err == nil && c != nil {
		f.closeClient(c, provider, "unpublished client")
	}
	if victim != nil {
		f.closeClient(victim.cached.client, victim.provider, "LRU eviction")
	}
	return req.client, req.err
}

// removeLocked detaches an entry. The caller must close it after unlocking.
func (f *ClientFactory) removeLocked(elem *list.Element) *lruEntry {
	entry := f.lruOrder.Remove(elem).(*lruEntry)
	delete(f.clients, entry.provider)
	metrics.ClientPoolSize.Set(float64(len(f.clients)))
	return entry
}

// closeClient closes a Snowflake client and logs any Close error at debug level.
// Close errors on database connections are rarely actionable, but logging aids
// post-mortem diagnostics.
func (f *ClientFactory) closeClient(c SnowflakeClient, provider, reason string) {
	if err := c.Close(); err != nil {
		f.logger.Debug("error closing Snowflake client",
			"provider", provider,
			"reason", reason,
			"error", err,
		)
	}
}

// Evict invalidates any pending build and closes the cached client.
func (f *ClientFactory) Evict(provider string) {
	f.mu.Lock()
	if active := f.pending[provider]; active != nil {
		active.cancel()
		delete(f.pending, provider)
	}
	var stale *lruEntry
	if elem := f.clients[provider]; elem != nil {
		stale = f.removeLocked(elem)
	}
	f.mu.Unlock()
	if stale != nil {
		f.closeClient(stale.cached.client, provider, "explicit eviction")
	}
}

// HasStaleHash returns true if the factory has a cached client for the provider
// whose hash differs from the given hash. This indicates credentials or config
// have changed and the client will be replaced on the next GetOrCreate call.
func (f *ClientFactory) HasStaleHash(provider, hash string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()

	elem, ok := f.clients[provider]
	if !ok {
		return false
	}

	return elem.Value.(*lruEntry).cached.hash != hash
}

// Close prevents new requests, invalidates pending builds and closes cached clients.
func (f *ClientFactory) Close() {
	f.mu.Lock()
	f.closed = true
	for _, req := range f.pending {
		req.cancel()
	}
	clear(f.pending)
	clients := f.clients
	f.clients = nil
	f.lruOrder.Init()
	metrics.ClientPoolSize.Set(0)
	f.mu.Unlock()

	for name, elem := range clients {
		entry := elem.Value.(*lruEntry)
		f.closeClient(entry.cached.client, name, "factory shutdown")
	}
}

// CollectDBStats publishes sql.DBStats metrics for all cached clients that
// support the StatsProvider interface. This should be called periodically
// (e.g., from a background ticker or alongside health checks).
//
// This method snapshots clients under the read lock and
// then performs I/O (gauge updates) outside the lock to avoid holding the
// lock during Prometheus operations.
func (f *ClientFactory) CollectDBStats() {
	f.mu.RLock()

	type snapshot struct {
		provider string
		sp       StatsProvider
	}

	snaps := make([]snapshot, 0, len(f.clients))

	for _, elem := range f.clients {
		entry := elem.Value.(*lruEntry)
		if sp, ok := entry.cached.client.(StatsProvider); ok {
			snaps = append(snaps, snapshot{provider: entry.provider, sp: sp})
		}
	}

	f.mu.RUnlock()

	for _, s := range snaps {
		stats := s.sp.Stats()
		metrics.RecordDBStats(
			s.provider,
			stats.MaxOpenConnections,
			stats.OpenConnections,
			stats.InUse,
			stats.Idle,
			stats.WaitCount,
			stats.WaitDuration,
		)
	}
}
