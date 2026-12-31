package refresolver

import (
	"bytes"
	"context"
	"errors"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

// LocalCredential returns a write-only value with its opaque source revision.
// The revision contains only Kubernetes metadata. No secret digest is published.
func LocalCredential(ctx context.Context, r client.Reader, ns string, ref api.SecretKeyReference) (string, string, error) {
	if err := ValidateRefNamespace(ns, ref.Namespace, nil); err != nil {
		return "", "", err
	}
	if b, _ := ctx.Value(boundaryKey{}).(*referenceBoundary); b != nil {
		r = b.reader
	}
	var secret corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: ref.Name}, &secret); err != nil {
		return "", "", errors.New("local credential Secret is unavailable")
	}
	raw := secret.Data[ref.Key]
	if len(raw) == 0 || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 || secret.ResourceVersion == "" || !secret.DeletionTimestamp.IsZero() {
		return "", "", errors.New("local credential requires a current, nonempty UTF-8 Secret key")
	}
	return string(raw), string(secret.UID) + "/" + secret.ResourceVersion, nil
}
