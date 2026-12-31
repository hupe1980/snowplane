package reconciler

import (
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
)

// Ignore unrelated GitOps annotations to avoid unnecessary remote work.
var snowplaneAnnotations = []string{
	snowplanev1alpha1.AnnotationReconcileTrigger,
	snowplanev1alpha1.AnnotationForceNew,
	snowplanev1alpha1.AnnotationForceDestroy,
	snowplanev1alpha1.AnnotationAllowDangerousGrant,
	snowplanev1alpha1.AnnotationAbandonOnDelete,
}

// LifecycleChangedPredicate catches finalizer registration, deletion and requests
// that do not bump the resource generation.
type LifecycleChangedPredicate struct {
	predicate.Funcs
	finalizer string
}

// Update ignores unrelated metadata edits and status-only writes.
func (p LifecycleChangedPredicate) Update(e event.UpdateEvent) bool {
	if e.ObjectOld == nil || e.ObjectNew == nil {
		return false
	}

	// Deletion starts with an UPDATE. Generation stays unchanged until
	// finalizers are released, so waiting for a Delete event deadlocks.
	if e.ObjectOld.GetDeletionTimestamp().IsZero() && !e.ObjectNew.GetDeletionTimestamp().IsZero() {
		return true
	}

	// The cache now contains the finalizer. Resume immediately without
	// issuing another read against stale state or scheduling a timer.
	if p.finalizer != "" && slices.Contains(e.ObjectNew.GetFinalizers(), p.finalizer) && !slices.Contains(e.ObjectOld.GetFinalizers(), p.finalizer) {
		return true
	}

	oldAnn := e.ObjectOld.GetAnnotations()
	newAnn := e.ObjectNew.GetAnnotations()

	for _, key := range snowplaneAnnotations {
		if oldAnn[key] != newAnn[key] {
			return true
		}
	}

	return false
}

// DesiredStateChanged filters status-only updates from the primary watch.
// Pass an empty finalizer if registration continues in the same pass.
func DesiredStateChanged(finalizer string) predicate.Predicate {
	return predicate.Or(
		predicate.GenerationChangedPredicate{},
		LifecycleChangedPredicate{finalizer: finalizer},
	)
}
