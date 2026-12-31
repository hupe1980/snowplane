package reconciler

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/metrics"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
	"github.com/hupe1980/snowplane/internal/utils/finalizers"
)

// A statement identifier may impose additional write restrictions.
type guardedOperation interface {
	CheckWrite(deleting bool) error
}

func (r *GenericReconciler[T, S, D]) checkWrite(ctx context.Context, obj T, id Identifier) (bool, error) {
	if guard, ok := id.(guardedOperation); ok {
		if err := guard.CheckWrite(!obj.GetDeletionTimestamp().IsZero()); err != nil {
			reason := api.ReasonTerminalError
			if !obj.GetDeletionTimestamp().IsZero() {
				reason = api.ReasonDeleteBlocked
			}
			conditions.SetNotReady(obj, reason, err.Error())
			conditions.SetNotSynced(obj, reason, err.Error())
			r.Recorder.Event(obj, corev1.EventTypeWarning, reason, err.Error())
			return false, r.patchStatus(ctx, obj)
		}
	}
	return true, nil
}

func (r *GenericReconciler[T, S, D]) hold(ctx context.Context, obj T) (ctrl.Result, error) {
	obj.GetCommonStatus().Binding.Phase = api.BindingHeld
	const msg = "Target or ownership evidence is no longer conclusive. Review the external object, retain it with Orphan, then explicitly adopt it through a fresh resource"
	conditions.SetNotReady(obj, api.ReasonVisibilityLost, msg)
	conditions.SetNotSynced(obj, api.ReasonVisibilityLost, msg)
	return ctrl.Result{}, r.patchStatus(ctx, obj)
}

func (r *GenericReconciler[T, S, D]) uncertainWrite(ctx context.Context, obj T) (ctrl.Result, error) {
	const msg = "External outcome uncertain. Check Snowflake query history before replacing the resource. Use " + api.AnnotationAbandonOnDelete + "=true to release it without further SQL"
	conditions.SetNotReady(obj, api.ReasonOperationUncertain, msg)
	conditions.SetNotSynced(obj, api.ReasonOperationUncertain, msg)
	r.Recorder.Event(obj, corev1.EventTypeWarning, api.ReasonOperationUncertain, msg)
	return ctrl.Result{}, r.patchStatus(ctx, obj)
}

// A retention-only adapter cannot dispatch a DROP, even with old CRDs or without admission.
func (r *GenericReconciler[T, S, D]) retentionOnly() bool {
	a, ok := r.Adapter.(interface{ RetainsTarget() bool })
	return ok && a.RetainsTarget()
}

func (r *GenericReconciler[T, S, D]) requireRetention(ctx context.Context, obj T) error {
	const msg = "Set spec.deletionPolicy to Orphan and remove force-destroy. Inventory retained data before manual disposal."
	conditions.SetNotReady(obj, api.ReasonParentRetentionRequired, msg)
	conditions.SetNotSynced(obj, api.ReasonParentRetentionRequired, msg)
	return r.patchStatus(ctx, obj)
}

// finalizeLocally covers every deletion that requires no Snowflake access.
// Never let missing credentials, a paused spec or a deleted parent block it.
func (r *GenericReconciler[T, S, D]) finalizeLocally(ctx context.Context, obj T) (bool, error) {
	if !finalizers.Has(obj, r.Adapter.FinalizerName()) {
		return true, nil
	}
	switch {
	case obj.GetManagementPolicies().IsObserveOnly():
		r.Recorder.Event(obj, corev1.EventTypeNormal, api.ReasonObserveOnly, "Observe-only finalizer removed without DROP")
	case obj.GetDeletionPolicy() == api.DeletionPolicyOrphan:
		r.Recorder.Event(obj, corev1.EventTypeNormal, api.ReasonDeleting, "Snowflake object orphaned by deletion policy")
	case api.IsAbandonOnDelete(obj.GetAnnotations()):
		r.Recorder.Event(obj, corev1.EventTypeWarning, api.ReasonOrphanedResource, "Snowflake object abandoned. Manual cleanup may be required")
		metrics.RecordOrphanedResource(r.Adapter.ResourceName())
	case obj.GetCommonStatus().Binding != nil && obj.GetCommonStatus().Binding.Phase == api.BindingRetained:
	// The previous release was interrupted. Only finish local cleanup.
	case obj.GetCommonStatus().Binding == nil:
		r.Recorder.Event(obj, corev1.EventTypeNormal, api.ReasonFinalizerRemoved, "No confirmed binding. Released without DROP")
	case r.retentionOnly():
		return true, r.requireRetention(ctx, obj)
	default:
		return false, nil
	}
	return true, r.releaseFinalizer(ctx, obj)
}

func (r *GenericReconciler[T, S, D]) releaseFinalizer(ctx context.Context, obj T) error {
	if err := r.releaseClaim(ctx, obj); err != nil {
		return err
	}
	base := obj.DeepCopyObject().(T)
	if !finalizers.Remove(obj, r.Adapter.FinalizerName()) {
		return nil
	}
	// A plain merge patch replaces the finalizer slice, losing concurrent additions.
	if err := r.Client.Patch(ctx, obj, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("removing finalizer: %w", err)
	}
	return nil
}

func (r *GenericReconciler[T, S, D]) reconcileDelete(ctx context.Context, obj T, svc S, id Identifier) (ctrl.Result, error) {
	binding := obj.GetCommonStatus().Binding
	if binding == nil || binding.Phase != api.BindingManaged {
		return r.uncertainWrite(ctx, obj)
	}
	if allowed, err := r.checkWrite(ctx, obj, id); !allowed {
		return ctrl.Result{}, err
	}
	// Recheck named objects and relationships, even when the previous
	// reconciliation saw a matching target. Arbitrary SQL has its own
	// acknowledgement and revert policy, not an object lookup.
	if operationFor(obj) != statementOperation {
		readCtx, cancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
		var obs *Observation[D]
		err := metrics.ObserveSnowflakeOp(r.Adapter.ResourceName(), "observe", func() error {
			var e error
			obs, e = r.Adapter.Observe(readCtx, svc, id)
			return e
		})
		cancel()
		if err != nil && !errors.Is(err, snowflake.ErrInconclusiveObservation) {
			const msg = "Could not verify the target before deletion. Check connectivity and role privileges. No deletion was sent"
			conditions.SetNotReady(obj, api.ReasonDeleteBlocked, msg)
			conditions.SetNotSynced(obj, api.ReasonDeleteBlocked, msg)
			r.bestEffortPatchStatus(ctx, obj)
			return ctrl.Result{}, fmt.Errorf("checking target before deletion: %w", comparisonFailure{err})
		}
		if err != nil || obs == nil || !obs.Exists {
			return r.hold(ctx, obj)
		}
	}
	if err := r.beginManagedWrite(ctx, obj, api.BindingReverting); err != nil {
		if errors.Is(err, errClaimConflict) {
			return r.hold(ctx, obj)
		}
		return ctrl.Result{}, err
	}
	opCtx, cancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
	defer cancel()
	name := r.Adapter.ResourceName()
	err := metrics.ObserveSnowflakeOp(name, "drop", func() error {
		return r.Adapter.Drop(opCtx, svc, id)
	})
	// Code 2003 can also mean "not authorized". Only a definitive absence
	// permits releasing the finalizer. Retry through the work queue.
	if err != nil && !snowflake.IsObjectNotFound(err) {
		err = r.publicFailure(err)
		if snowflake.IsTerminalError(err) || snowflake.IsObjectNotExistOrNotAuthorized(err) {
			msg := fmt.Sprintf("Cannot drop %s: %v. Restore access or set %s=true to abandon", name, err, api.AnnotationAbandonOnDelete)
			conditions.SetNotReady(obj, api.ReasonDeleteBlocked, msg)
			conditions.SetNotSynced(obj, api.ReasonDeleteBlocked, msg)
			r.Recorder.Event(obj, corev1.EventTypeWarning, api.ReasonDeleteBlocked, msg)
			return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, r.patchStatus(ctx, obj)
		}
		conditions.SetNotReady(obj, api.ReasonDeleting, fmt.Sprintf("failed to drop %s: %v", name, err))
		conditions.SetNotSynced(obj, api.ReasonReconcileError, err.Error())
		r.Recorder.Event(obj, corev1.EventTypeWarning, api.ReasonReconcileError, fmt.Sprintf("Failed to drop %s: %v", name, err))
		r.bestEffortPatchStatus(ctx, obj)
		return ctrl.Result{}, err
	}
	r.Recorder.Event(obj, corev1.EventTypeNormal, api.ReasonDeleting, fmt.Sprintf("%s %q dropped", name, obj.GetSpecName()))
	return ctrl.Result{}, r.releaseFinalizer(ctx, obj)
}
