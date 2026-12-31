//go:build integration

package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	core "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// Both workers read the initial ConfigMap before either can write. Kubernetes
// must reject the losing Update by resourceVersion, including on a lost reply.
func TestReleaseJournalConflict(t *testing.T) {
	env := &envtest.Environment{}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	api, err := core.NewForConfig(cfg)
	require.NoError(t, err)
	f := newFixture()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err = api.Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: f.a.Namespace}}, metav1.CreateOptions{})
	require.NoError(t, err)
	j := api.ConfigMaps(f.a.Namespace)
	cm, err := j.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: f.p.Request.journalName()}, Data: f.j.cm.Data}, metav1.CreateOptions{})
	require.NoError(t, err)
	f.a.JournalUID = string(cm.UID)
	now := func() time.Time { return time.Unix(f.clock, 0) }
	var ready atomic.Int32
	barrier := make(chan struct{})
	var group sync.WaitGroup
	sessions := [2]*testSession{{lost: true}, {lost: true}}
	var failures [2]error
	for i, s := range sessions {
		group.Go(func() {
			_, failures[i] = run(ctx, f.p, f.a, j, now, func(context.Context) (session, func(), error) {
				if ready.Add(1) == 2 {
					close(barrier)
				}
				select {
				case <-barrier:
					return s, func() {}, nil
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				}
			})
		})
	}
	group.Wait()
	require.ErrorIs(t, failures[0], errPending)
	require.ErrorIs(t, failures[1], errPending)
	require.Equal(t, 1, len(sessions[0].submits)+len(sessions[1].submits))
	_, err = run(ctx, f.p, f.a, j, now, nil)
	require.ErrorIs(t, err, errPending)
	f.next("confirm", f.p.Request.Commit)
	recovery := &testSession{}
	state, err := run(ctx, f.p, f.a, j, now, func(context.Context) (session, func(), error) { return recovery, func() {}, nil })
	require.NoError(t, err)
	require.Equal(t, verified, state)
	require.Empty(t, recovery.submits)
}
