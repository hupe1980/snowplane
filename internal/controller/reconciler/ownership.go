package reconciler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	corev1 "k8s.io/api/core/v1"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/metrics"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// A short lookup hint for operators. Only the protected Lease arbitrates claims.
const externalNameHashLength = 16

// ComputeExternalNameHash returns a truncated SHA-256 hex digest of the
// Snowflake fully-qualified name. The output is safe for use as a Kubernetes
// label value (alphanumeric, ≤63 chars).
func ComputeExternalNameHash(fqn string) string {
	h := sha256.Sum256([]byte(fqn))
	return hex.EncodeToString(h[:])[:externalNameHashLength]
}

// setExternalNameLabel stamps the external-name-hash label on the object's
// metadata. This label is used for finding resources with similar names.
func setExternalNameLabel[T ManagedResource](obj T, hash string) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = make(map[string]string)
	}

	labels[snowplanev1alpha1.LabelExternalNameHash] = hash
	obj.SetLabels(labels)
}

func (r *GenericReconciler[T, S, D]) reportConflict(ctx context.Context, obj T) error {
	const msg = "ownership conflict. Another resource already manages this Snowflake target"
	conditions.SetNotReady(obj, snowplanev1alpha1.ReasonConflictDetected, msg)
	conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonConflictDetected, msg)
	r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonConflictDetected, msg)
	metrics.RecordOwnershipConflict(r.Adapter.ResourceName())
	return r.patchStatus(ctx, obj)
}
