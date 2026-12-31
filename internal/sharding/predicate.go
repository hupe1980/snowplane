// Package sharding assigns each reconcile key to one manager at a fixed
// shard count. Every shard watches dependencies, whose keys can differ
// from the keys of the resources they enqueue.
package sharding

import (
	"context"
	"fmt"
	"hash/fnv"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// Options configures the sharding predicate.
type Options struct {
	ShardID    int // zero-based
	ShardCount int // one disables sharding
}

// Enabled returns true when horizontal sharding is active.
func (o Options) Enabled() bool {
	return o.ShardCount > 1
}

// Validate returns an error if the options are invalid.
func (o Options) Validate() error {
	if o.ShardCount < 1 {
		return fmt.Errorf("shard-count must be >= 1, got %d", o.ShardCount)
	}
	if o.ShardID < 0 || o.ShardID >= o.ShardCount {
		return fmt.Errorf("shard-id must be in [0, %d), got %d", o.ShardCount, o.ShardID)
	}
	return nil
}

type partition struct {
	predicate.Predicate
	opts Options
}

// NewPredicate matches primary events and reconcile requests by the same key.
func NewPredicate(opts Options) predicate.Predicate {
	if !opts.Enabled() {
		return predicate.Funcs{}
	}
	return partition{
		Predicate: predicate.NewPredicateFuncs(func(obj client.Object) bool {
			return objectShard(obj, opts.ShardCount) == opts.ShardID
		}),
		opts: opts,
	}
}

// Primary adds the optional shard filter to the For watch only. Applying it
// globally would discard dependency events on the shard that owns the child.
func Primary(desired, shard predicate.Predicate) predicate.Predicate {
	if shard == nil {
		return desired
	}
	return predicate.And(desired, shard)
}

// OwnsRequest checks the mapped key, including requests from secondary watches.
func OwnsRequest(shard predicate.Predicate, req reconcile.Request) bool {
	if shard == nil {
		return true
	}
	if p, ok := shard.(partition); ok {
		return keyShard(req.Namespace, req.Name, p.opts.ShardCount) == p.opts.ShardID
	}
	return shard.Generic(event.GenericEvent{Object: &metav1.PartialObjectMetadata{
		ObjectMeta: metav1.ObjectMeta{Namespace: req.Namespace, Name: req.Name},
	}})
}

// ForRequests guards all paths into a reconciler, including arbitrary adapter
// watches. Non-owners perform no object reads or external operations.
func ForRequests(shard predicate.Predicate, next reconcile.Reconciler) reconcile.Reconciler {
	if shard == nil {
		return next
	}
	return reconcile.Func(func(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
		if !OwnsRequest(shard, req) {
			return reconcile.Result{}, nil
		}
		return next.Reconcile(ctx, req)
	})
}

func objectShard(obj client.Object, count int) int {
	return keyShard(obj.GetNamespace(), obj.GetName(), count)
}

func keyShard(namespace, name string, count int) int {
	h := fnv.New32a()
	if namespace != "" {
		_, _ = h.Write([]byte(namespace))
		_, _ = h.Write([]byte("/"))
	}
	_, _ = h.Write([]byte(name))

	return int(uint64(h.Sum32()) % uint64(count)) //nolint:gosec // positive validated shard count
}
