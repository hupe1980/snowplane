package clientfactory

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hupe1980/snowplane/internal/clients/snowflake"
)

func TestInvalidCredentialsLeaveFactoryEmpty(t *testing.T) {
	t.Parallel()
	f := NewClientFactory()
	defer f.Close()
	got, err := f.GetOrCreate(t.Context(), "ns/acct", "v1", snowflake.Config{})
	require.ErrorContains(t, err, "provide a password")
	require.Nil(t, got)
	require.Empty(t, f.clients)
	require.Empty(t, f.pending)
}

func BenchmarkGetOrCreateCacheHit(b *testing.B) {
	f := NewTestClientFactoryWithFn(func(context.Context, snowflake.Config) (SnowflakeClient, error) {
		return &fakeClient{}, nil
	})
	defer f.Close()
	ctx := b.Context()
	_, err := f.GetOrCreate(ctx, "ns/acct", "v1", snowflake.Config{})
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.GetOrCreate(ctx, "ns/acct", "v1", snowflake.Config{}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestConstructionInvalidation(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"rotation", "eviction", "shutdown"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()

			started, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			old, fresh := &fakeClient{}, &fakeClient{}
			f := NewTestClientFactoryWithFn(func(_ context.Context, cfg snowflake.Config) (SnowflakeClient, error) {
				if cfg.Account == "old" {
					close(started)
					<-release // Simulate a driver that ignores cancellation.
					return old, nil
				}
				return fresh, nil
			})
			defer f.Close()
			ctx := t.Context()
			result := make(chan error, 1)
			go func() {
				_, err := f.GetOrCreate(ctx, "ns/acct", "v1", snowflake.Config{Account: "old"})
				result <- err
			}()
			<-started
			switch op {
			case "rotation":
				c, err := f.GetOrCreate(ctx, "ns/acct", "v2", snowflake.Config{Account: "new"})
				require.NoError(t, err)
				require.Same(t, fresh, c)
			case "eviction":
				f.Evict("ns/acct")
			case "shutdown":
				f.Close()
			}
			unblock()
			require.Error(t, <-result, "a stale request cannot receive a client for a different configuration")
			require.True(t, old.closed.Load())
			if op == "rotation" {
				require.False(t, fresh.closed.Load())
				require.False(t, f.HasStaleHash("ns/acct", "v2"))
			} else {
				require.Empty(t, f.clients)
			}
			if op == "shutdown" {
				_, err := f.GetOrCreate(ctx, "another", "v1", snowflake.Config{})
				require.Error(t, err)
			}
		})
	}
}

func TestConcurrentConstructionRespectsCapacity(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	f := NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (SnowflakeClient, error) {
		started <- struct{}{}
		<-gate
		return &fakeClient{}, nil
	}).WithMaxSize(1)
	defer f.Close()
	results := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		go func() {
			_, err := f.GetOrCreate(t.Context(), id, "v1", snowflake.Config{})
			results <- err
		}()
	}
	<-started
	<-started
	close(gate)
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	require.Len(t, f.clients, 1)
	require.Equal(t, 1, f.lruOrder.Len())
}

type slowCloseClient struct {
	fakeClient
	started chan struct{}
	release chan struct{}
}

func (c *slowCloseClient) Close() error {
	close(c.started)
	<-c.release
	return nil
}

func TestEvictionDoesNotBlockOtherProviders(t *testing.T) {
	t.Parallel()
	slow := &slowCloseClient{started: make(chan struct{}), release: make(chan struct{})}
	f := NewTestClientFactoryWithFn(func(_ context.Context, cfg snowflake.Config) (SnowflakeClient, error) {
		if cfg.Account == "slow" {
			return slow, nil
		}
		return &fakeClient{}, nil
	})
	defer f.Close()
	_, err := f.GetOrCreate(t.Context(), "one", "v1", snowflake.Config{Account: "slow"})
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		f.Evict("one")
		close(done)
	}()
	<-slow.started
	defer func() { close(slow.release); <-done }()
	fast := make(chan error, 1)
	go func() {
		_, err := f.GetOrCreate(t.Context(), "two", "v1", snowflake.Config{})
		fast <- err
	}()
	select {
	case err := <-fast:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("slow close held the client factory lock")
	}
}

func TestCancelledCacheWaiterReturnsImmediately(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	f := NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (SnowflakeClient, error) {
		close(started)
		<-release
		return &fakeClient{}, nil
	})
	defer f.Close()
	done := make(chan struct{})
	go func() {
		_, _ = f.GetOrCreate(t.Context(), "one", "v1", snowflake.Config{})
		close(done)
	}()
	<-started
	defer func() { close(release); <-done }()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := f.GetOrCreate(ctx, "one", "v1", snowflake.Config{})
		result <- err
	}()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(2 * time.Second):
		t.Fatal("caller cancellation was ignored")
	}
}
