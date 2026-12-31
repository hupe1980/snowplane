package refresolver

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
)

// ProviderRefIndex is shared by the ProviderConfig deletion guard and watches.
const ProviderRefIndex = ".spec.providerRef.name"

// ReferenceKeys uses the same namespace default as ResolveLocalRef. A child
// can reference a parent outside its own namespace, even on another shard.
// The index only schedules work. ResolveLocalRef still authorizes each read.
func ReferenceKeys(namespace string, refs ...*v1alpha1.ObjectReference) []string {
	var keys []string
	for _, ref := range refs {
		if ref == nil || ref.Name == "" {
			continue
		}
		ns := ref.Namespace
		if ns == "" {
			ns = namespace
		}
		keys = append(keys, ns+"/"+ref.Name)
	}
	return keys
}

// Dependency pairs an indexed field with the parent kind that supplies its keys.
type Dependency[T client.Object] struct {
	parent client.Object
	index  string
	keys   func(T) []string
}

// On combines all references to the same parent kind in one index and watch.
func On[T client.Object](parent client.Object, index string, keys func(T) []string) Dependency[T] {
	return Dependency[T]{parent: parent, index: index, keys: keys}
}

// Watch registers each reverse index and its corresponding event handler together.
func Watch[T client.Object](child T, list client.ObjectList, parents ...Dependency[T]) func(context.Context, ctrl.Manager, *builder.Builder) error {
	return func(ctx context.Context, mgr ctrl.Manager, bldr *builder.Builder) error {
		for _, dep := range parents {
			if err := mgr.GetFieldIndexer().IndexField(ctx, child, dep.index, func(obj client.Object) []string {
				return dep.keys(obj.(T))
			}); err != nil {
				return fmt.Errorf("creating field indexer for %T %s: %w", child, dep.index, err)
			}
			watchIndex(mgr, bldr, list, dep.parent, dep.index)
		}
		return nil
	}
}

type scopedObject interface {
	client.Object
	GetSpecDatabaseRef() *v1alpha1.ObjectReference
	GetSpecSchemaRef() *v1alpha1.ObjectReference
}

// WatchScope covers the common database and schema references of schema-scoped resources.
func WatchScope[T scopedObject](child T, list client.ObjectList, extra ...Dependency[T]) func(context.Context, ctrl.Manager, *builder.Builder) error {
	return Watch(child, list, append(extra,
		On(&v1alpha1.Database{}, ".spec.databaseRef.name", func(obj T) []string {
			return ReferenceKeys(obj.GetNamespace(), obj.GetSpecDatabaseRef())
		}),
		On(&v1alpha1.Schema{}, ".spec.schemaRef.name", func(obj T) []string {
			return ReferenceKeys(obj.GetNamespace(), obj.GetSpecSchemaRef())
		}),
	)...)
}

// WatchProvider reuses the reverse index registered by IndexProviderReferences.
func WatchProvider(mgr ctrl.Manager, bldr *builder.Builder, gvk schema.GroupVersionKind) error {
	obj, err := mgr.GetScheme().New(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err != nil {
		return fmt.Errorf("resolving list for %s provider watch: %w", gvk.Kind, err)
	}
	list, ok := obj.(client.ObjectList)
	if !ok {
		return fmt.Errorf("invalid list type %T for %s provider watch", obj, gvk.Kind)
	}
	watchIndex(mgr, bldr, list, &v1alpha1.ProviderConfig{}, ProviderRefIndex)
	return nil
}

func watchIndex(mgr ctrl.Manager, bldr *builder.Builder, list client.ObjectList, parent client.Object, index string) {
	mapFn := MapByFieldIndex(mgr.GetClient(), func() client.ObjectList {
		return list.DeepCopyObject().(client.ObjectList)
	}, index, fmt.Sprintf("listing %T for %T watch", list, parent))
	bldr.Watches(parent, EnqueueByKey(mapFn), builder.WithPredicates(dependencyChanged()))
}

// EnqueueByKey maps a parent by immutable kind, namespace and name only.
// EnqueueRequestsFromMapFunc ordinarily lists children twice on every update,
// once for each version of the parent. Both versions have the same key.
func EnqueueByKey(mapper handler.MapFunc) handler.EventHandler {
	return keyHandler{handler.EnqueueRequestsFromMapFunc(mapper)}
}

type keyHandler struct{ handler.EventHandler }

func (h keyHandler) Update(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	h.Generic(ctx, event.GenericEvent{Object: e.ObjectNew}, q)
}

// A periodic status heartbeat should not fan out to all children. Watch the
// properties used for reference resolution, including readiness transitions.
// Initial list events on the primary watch already schedule every child.
func dependencyChanged() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool { return !e.IsInInitialList },
		UpdateFunc: func(e event.UpdateEvent) bool {
			old, next := e.ObjectOld, e.ObjectNew
			if old.GetUID() != next.GetUID() || old.GetGeneration() != next.GetGeneration() ||
				!old.GetDeletionTimestamp().Equal(next.GetDeletionTimestamp()) {
				return true
			}
			return dependencyState(old) != dependencyState(next)
		},
	}
}

type resolvedState struct {
	credentialVersion string
	ready             bool
	name              string
	generation        int64
}

func dependencyState(obj client.Object) resolvedState {
	state := resolvedState{}
	if conditioned, ok := obj.(ConditionedClientObject); ok {
		state.ready = readyForReference(conditioned)
	}
	switch o := obj.(type) {
	case ReferableObject:
		state.name = o.GetFullyQualifiedName()
		if resource, ok := o.(interface{ GetCommonStatus() *v1alpha1.CommonStatus }); ok {
			if source := resource.GetCommonStatus().Source; source != nil {
				state.credentialVersion = source.CredentialVersion
			}
		}
	case *v1alpha1.ProviderConfig:
		state.generation = o.Status.ObservedGeneration
		state.credentialVersion = o.Status.CredentialVersion
	}
	return state
}
