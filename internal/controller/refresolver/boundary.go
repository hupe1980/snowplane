package refresolver

import (
	"context"
	"errors"

	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

// Each reconciliation keeps its own evidence until the final pre-write check.
type boundaryKey struct{}
type referenceBoundary struct {
	reader    client.Reader
	target    api.ProviderIdentity
	parentUID string
	parents   []ConditionedClientObject
	check     func(context.Context, client.Reader) error
}

// WithBoundary binds all resolved parents to one verified target account.
func WithBoundary(ctx context.Context, r client.Reader, target api.ProviderIdentity, parentUID string, check func(context.Context, client.Reader) error) context.Context {
	return context.WithValue(ctx, boundaryKey{}, &referenceBoundary{reader: r, target: target, parentUID: parentUID, check: check})
}

func verifyReference(ctx context.Context, obj ConditionedClientObject) bool {
	b, _ := ctx.Value(boundaryKey{}).(*referenceBoundary)
	if b == nil {
		return true
	}
	if !b.matches(ctx, obj) {
		return false
	}
	b.parents = append(b.parents, obj)
	return true
}

func (b *referenceBoundary) matches(ctx context.Context, obj ConditionedClientObject) bool {
	ref, ok := obj.(interface {
		GetProviderRef() api.ProviderReference
		GetCommonStatus() *api.CommonStatus
		GetPaused() bool
	})
	if !ok || ref.GetPaused() || obj.GetUID() == "" {
		return false
	}
	if b.parentUID != "" {
		if _, database := obj.(*api.Database); !database || b.parentUID != string(obj.GetUID()) {
			return false
		}
	}
	source := ref.GetCommonStatus().Source
	if source == nil || source.ProviderIdentity != b.target || source.ResourceUID != string(obj.GetUID()) || source.ProviderUID == "" {
		return false
	}
	key := ref.GetProviderRef()
	if key.Namespace == "" {
		key.Namespace = obj.GetNamespace()
	}
	var pc api.ProviderConfig
	if err := b.reader.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: key.Name}, &pc); err != nil {
		return false
	}
	return string(pc.UID) == source.ProviderUID && pc.Generation == source.ProviderGeneration &&
		source.CredentialVersion != "" && source.CredentialVersion == pc.Status.CredentialVersion &&
		pc.Status.Identity != nil && *pc.Status.Identity == b.target && readyForReference(&pc)
}

// Revalidate checks the same resource version, provider credentials and parent snapshots
// immediately before dispatch. It cannot provide a transaction across two systems.
func Revalidate(ctx context.Context, obj client.Object) error {
	b, _ := ctx.Value(boundaryKey{}).(*referenceBoundary)
	if b == nil {
		return nil
	}
	if b.parentUID != "" && len(b.parents) == 0 {
		return ErrReferenceNotReady
	}
	current := obj.DeepCopyObject().(client.Object)
	if err := b.reader.Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
		return err
	}
	if current.GetUID() != obj.GetUID() || current.GetResourceVersion() != obj.GetResourceVersion() {
		return errors.New("resource changed before dispatch")
	}
	for _, parent := range b.parents {
		fresh := parent.DeepCopyObject().(ConditionedClientObject)
		if err := b.reader.Get(ctx, client.ObjectKeyFromObject(parent), fresh); err != nil {
			return ErrReferenceNotReady
		}
		if fresh.GetResourceVersion() != parent.GetResourceVersion() || fresh.GetUID() != parent.GetUID() || !readyForReference(fresh) || !b.matches(ctx, fresh) {
			return ErrReferenceNotReady
		}
	}
	return b.check(ctx, b.reader)
}
