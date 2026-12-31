package fieldexport

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/hupe1980/snowplane/api/v1alpha1"
)

// Each annotation maps an export's immutable UID to its immutable destination
// key. A key and its claim are always written together, including on creation.
const (
	claimPrefix       = "snowplane.hupe1980.github.io/export-"
	createdAnnotation = "snowplane.hupe1980.github.io/fieldexport-created"
)

// A nil value releases this export's claim. An empty value exports an empty key.
func (r *Reconciler) syncTarget(ctx context.Context, fe *v1alpha1.FieldExport, value *string) error {
	switch fe.Spec.To.Kind {
	case v1alpha1.FieldExportTargetConfigMap:
		cm := &corev1.ConfigMap{}
		return syncKey(ctx, r, fe, cm, &cm.Data, value)
	case v1alpha1.FieldExportTargetSecret:
		secret := &corev1.Secret{}
		return syncKey(ctx, r, fe, secret, &secret.Data, value)
	default:
		if value == nil {
			return nil
		}
		return fmt.Errorf("unsupported target kind %q", fe.Spec.To.Kind)
	}
}

// ConfigMaps and Secrets have the same ownership rules and different data types.
func syncKey[T string | []byte](ctx context.Context, r *Reconciler, fe *v1alpha1.FieldExport, dst client.Object, data *map[string]T, value *string) error {
	if fe.UID == "" {
		return fmt.Errorf("missing FieldExport UID")
	}

	key := fe.Spec.To.Key
	claim := claimPrefix + string(fe.UID)
	nn := client.ObjectKey{Namespace: fe.Namespace, Name: fe.Spec.To.Name}

	// A stale cache miss immediately after a successful export must not
	// release the finalizer and strand the key.
	var reader client.Reader = r.client
	if value == nil {
		reader = r.cleanupReader
	}
	err := reader.Get(ctx, nn, dst)
	if apierrors.IsNotFound(err) && value != nil {
		dst.SetNamespace(nn.Namespace)
		dst.SetName(nn.Name)
		dst.SetLabels(map[string]string{managedByLabel: managedByValue})
		dst.SetAnnotations(map[string]string{claim: key, createdAnnotation: "true"})
		*data = map[string]T{key: T(*value)}
		return r.client.Create(ctx, dst)
	}
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	annotations := dst.GetAnnotations()
	managed := dst.GetLabels()[managedByLabel] == managedByValue
	owned := managed && annotations[claim] == key && key != ""
	if value == nil && !owned {
		return nil
	}
	if !managed {
		return fmt.Errorf("%s %s requires label %s=%s", fe.Spec.To.Kind, nn, managedByLabel, managedByValue)
	}

	otherClaim := false
	for name, claimed := range annotations {
		if name != claim && strings.HasPrefix(name, claimPrefix) {
			otherClaim = true
			if claimed == key {
				return fmt.Errorf("target key %q is already claimed by another FieldExport", key)
			}
		}
	}

	current, exists := (*data)[key]
	if value != nil {
		if exists && !owned {
			return fmt.Errorf("target key %q already exists without this FieldExport's claim", key)
		}
		if exists && string(current) == *value {
			return nil
		}
	}

	base := dst.DeepCopyObject().(client.Object)
	if value == nil {
		delete(*data, key)
		delete(annotations, claim)
		cm, isConfigMap := dst.(*corev1.ConfigMap)
		// Opting in to key management does not transfer ownership of a
		// pre-existing target, including an otherwise empty one.
		created := annotations[createdAnnotation] == "true" && len(dst.GetOwnerReferences()) == 0
		if created && len(*data) == 0 && !otherClaim && (!isConfigMap || len(cm.BinaryData) == 0) {
			uid, version := dst.GetUID(), dst.GetResourceVersion()
			return client.IgnoreNotFound(r.client.Delete(ctx, dst, client.Preconditions{
				UID: &uid, ResourceVersion: &version,
			}))
		}
	} else {
		if *data == nil {
			*data = make(map[string]T)
		}
		if annotations == nil {
			annotations = make(map[string]string)
		}
		annotations[claim] = key
		(*data)[key] = T(*value)
	}
	dst.SetAnnotations(annotations)
	return r.client.Patch(ctx, dst, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
}
