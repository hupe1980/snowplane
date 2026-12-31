package reconciler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	coordination "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// A Lease is used for atomic create, never for time-based takeover. Cleanup
// checks both the owning CR UID and the Lease's own version and UID.
type claimStore struct {
	namespace string
	writer    client.Client
	reader    client.Reader // direct reads avoid stale informer decisions
}

var errClaimConflict = errors.New("another resource owns this target or the reservation has changed")

func claimName(kind string, b *api.ResourceBinding) string {
	switch kind {
	case "SecondaryDatabase", "SharedDatabase":
		kind = "Database"
	case "PrimaryConnection", "SecondaryConnection":
		kind = "Connection"
	case "InternalStage", "ExternalStage":
		kind = "Stage"
	case "MaterializedView", "View", "DynamicTable", "ExternalTable":
		kind = "Table"
	}
	switch {
	case strings.HasPrefix(kind, "StreamOn"):
		kind = "Stream"
	case strings.HasPrefix(kind, "Function") || kind == "ExternalFunction":
		kind = "Function"
	case strings.HasPrefix(kind, "Procedure"):
		kind = "Procedure"
	case strings.HasPrefix(kind, "SecretWith"):
		kind = "Secret"
	case strings.Contains(kind, "Integration"):
		kind = "Integration"
	}
	key := strings.Join([]string{strings.ToUpper(b.Account), strings.ToUpper(b.Region), kind, b.Identifier}, "\x00")
	hash := sha256.Sum256([]byte(key))
	return "snowplane-" + hex.EncodeToString(hash[:])
}

func (s *claimStore) acquire(ctx context.Context, key string, uid types.UID) error {
	if uid == "" {
		return errors.New("a resource UID is required for ownership")
	}
	holder := string(uid)
	lease := &coordination.Lease{ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: s.namespace}, Spec: coordination.LeaseSpec{HolderIdentity: &holder}}
	if err := s.writer.Create(ctx, lease); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("reserving Snowflake target: %w", err)
		}
		_, err = s.owned(ctx, key, uid)
		return err
	}
	return nil
}

func (s *claimStore) owned(ctx context.Context, key string, uid types.UID) (*coordination.Lease, error) {
	var lease coordination.Lease
	if err := s.reader.Get(ctx, client.ObjectKey{Namespace: s.namespace, Name: key}, &lease); err != nil {
		return nil, err
	}
	if uid == "" || !lease.DeletionTimestamp.IsZero() || lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != string(uid) {
		return nil, errClaimConflict
	}
	return &lease, nil
}

func (s *claimStore) release(ctx context.Context, key string, uid types.UID) error {
	lease, err := s.owned(ctx, key, uid)
	if errors.Is(err, errClaimConflict) || apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return client.IgnoreNotFound(s.writer.Delete(ctx, lease, client.Preconditions{UID: &lease.UID, ResourceVersion: &lease.ResourceVersion}))
}

func (r *GenericReconciler[T, S, D]) reserve(ctx context.Context, obj T, target *api.ResourceBinding) (bool, error) {
	if r.claims == nil {
		return true, nil
	}
	if err := refresolver.Revalidate(ctx, obj); err != nil {
		return false, r.cancelUnsubmitted(ctx, obj, nil, err)
	}
	key := claimName(r.GVK.Kind, target)
	if err := r.claims.acquire(ctx, key, obj.GetUID()); err != nil {
		if errors.Is(err, errClaimConflict) {
			// A foreign reservation is conclusive. No statement was submitted,
			// so there is no outstanding attempt to recover on a later pass.
			obj.GetCommonStatus().Binding = nil
			return false, r.reportConflict(ctx, obj)
		}
		return false, err
	}
	return true, nil
}

// Save intent first. A provider, parent or credential may change while the
// status update is in flight. Validate the latest evidence before dispatch.
func (r *GenericReconciler[T, S, D]) beginManagedWrite(ctx context.Context, obj T, phase api.BindingPhase) error {
	binding := obj.GetCommonStatus().Binding
	if binding == nil || binding.Phase != api.BindingManaged {
		return errClaimConflict
	}
	previous := *binding
	if err := r.markWrite(ctx, obj, phase); err != nil {
		return err
	}
	if r.claims == nil {
		return nil
	}
	_, err := r.claims.owned(ctx, claimName(r.GVK.Kind, binding), obj.GetUID())
	if apierrors.IsNotFound(err) || errors.Is(err, errClaimConflict) {
		return errClaimConflict
	}
	if err == nil {
		err = refresolver.Revalidate(ctx, obj)
	}
	if err != nil {
		return r.cancelUnsubmitted(ctx, obj, &previous, err)
	}
	return nil
}

// Only safe before calling an adapter. A failed conditional status update
// leaves the durable operation fenced for manual inspection.
func (r *GenericReconciler[T, S, D]) cancelUnsubmitted(ctx context.Context, obj T, previous *api.ResourceBinding, cause error) error {
	obj.GetCommonStatus().Binding = previous
	const msg = "Authorization or target changed before dispatch. No SQL was sent. Check the provider, credentials and references"
	conditions.SetNotReady(obj, api.ReasonDependencyNotReady, msg)
	conditions.SetNotSynced(obj, api.ReasonDependencyNotReady, msg)
	if err := r.patchStatus(ctx, obj); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (r *GenericReconciler[T, S, D]) releaseClaim(ctx context.Context, obj T) error {
	if r.claims == nil {
		return nil
	}
	b := obj.GetCommonStatus().Binding
	if b == nil {
		return nil
	}
	// Revoke local authority before unlocking the target. A conflicting
	// status write leaves the reservation intact.
	if b.Phase != api.BindingRetained {
		b.Phase = api.BindingRetained
		if err := r.patchStatus(ctx, obj); err != nil {
			return err
		}
	}
	return r.claims.release(ctx, claimName(r.GVK.Kind, b), obj.GetUID())
}
