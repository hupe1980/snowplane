package fieldexport

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/testutil"
)

func targetExport(kind v1alpha1.FieldExportTargetKind) *v1alpha1.FieldExport {
	return &v1alpha1.FieldExport{
		ObjectMeta: metav1.ObjectMeta{
			Name: "export", UID: "original", Namespace: "tenant", Finalizers: []string{finalizerName},
		},
		Spec: v1alpha1.FieldExportSpec{
			To: v1alpha1.FieldExportTarget{Kind: kind, Name: "shared", Key: "db"},
		},
	}
}

func TestTargetRejectsUnclaimedKeysAndUnmanagedTargets(t *testing.T) {
	t.Parallel()
	for _, managed := range []bool{false, true} {
		fe := targetExport(v1alpha1.FieldExportTargetSecret)
		target := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "tenant"},
			Data:       map[string][]byte{"db": []byte("keep")},
		}
		if managed {
			target.Labels = map[string]string{managedByLabel: managedByValue}
		}

		c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).WithObjects(target).Build()
		r := NewReconciler(c, record.NewFakeRecorder(10))
		value := "replace"
		require.Error(t, r.syncTarget(t.Context(), fe, &value))
		require.NoError(t, r.syncTarget(t.Context(), fe, nil))

		var got corev1.Secret
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(target), &got))
		assert.Equal(t, target.Data, got.Data)
		assert.Empty(t, got.Annotations)
	}
}

func TestTargetClaimSurvivesRestartAndRejectsReusedName(t *testing.T) {
	t.Parallel()
	c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).Build()
	fe := targetExport(v1alpha1.FieldExportTargetConfigMap)
	r := NewReconciler(c, record.NewFakeRecorder(10))
	value := ""
	require.NoError(t, r.syncTarget(t.Context(), fe, &value))

	// Simulate a restart before the FieldExport status write. The claim
	// travels with the destination data and binds to the original UID.
	r = NewReconciler(c, record.NewFakeRecorder(10))
	other := fe.DeepCopy()
	other.UID = "replacement"
	require.Error(t, r.syncTarget(t.Context(), other, &value))
	require.NoError(t, r.syncTarget(t.Context(), other, nil))

	nn := client.ObjectKey{Namespace: fe.Namespace, Name: fe.Spec.To.Name}
	var cm corev1.ConfigMap
	require.NoError(t, c.Get(t.Context(), nn, &cm))
	assert.Contains(t, cm.Data, "db")
	assert.Equal(t, "db", cm.Annotations[claimPrefix+"original"])

	other.Spec.To.Key = "schema"
	require.NoError(t, r.syncTarget(t.Context(), other, &value))
	require.NoError(t, r.syncTarget(t.Context(), fe, nil))
	var shared corev1.ConfigMap
	require.NoError(t, c.Get(t.Context(), nn, &shared))
	assert.Equal(t, map[string]string{"schema": ""}, shared.Data)
	assert.Equal(t, map[string]string{claimPrefix + "replacement": "schema", createdAnnotation: "true"}, shared.Annotations)
	require.NoError(t, r.syncTarget(t.Context(), other, nil))
	assert.True(t, apierrors.IsNotFound(c.Get(t.Context(), nn, &corev1.ConfigMap{})))
}

func TestTargetCleanupPreservesBinaryData(t *testing.T) {
	t.Parallel()
	fe := targetExport(v1alpha1.FieldExportTargetConfigMap)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: fe.Namespace, Labels: map[string]string{managedByLabel: managedByValue}},
		BinaryData: map[string][]byte{"file": {1, 2}},
	}
	c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).WithObjects(cm).Build()
	r := NewReconciler(c, record.NewFakeRecorder(10))
	value := "managed"
	require.NoError(t, r.syncTarget(t.Context(), fe, &value))
	require.NoError(t, r.syncTarget(t.Context(), fe, nil))
	var got corev1.ConfigMap
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(cm), &got))
	assert.Empty(t, got.Data)
	assert.Empty(t, got.Annotations)
	assert.Equal(t, cm.BinaryData, got.BinaryData)
}

func TestTargetCleanupConflictKeepsFinalizer(t *testing.T) {
	t.Parallel()
	fe := targetExport(v1alpha1.FieldExportTargetSecret)
	now := metav1.Now()
	fe.DeletionTimestamp = &now
	target := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: "shared", Namespace: fe.Namespace, UID: "secret-uid", ResourceVersion: "7",
			Labels:      map[string]string{managedByLabel: managedByValue},
			Annotations: map[string]string{claimPrefix + "original": "db", createdAnnotation: "true"},
		},
		Data: map[string][]byte{"db": []byte("content")},
	}
	conflict := errors.New("target changed")
	c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).
		WithObjects(fe, target).WithStatusSubresource(fe).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(_ context.Context, _ client.WithWatch, _ client.Object, opts ...client.DeleteOption) error {
				o := (&client.DeleteOptions{}).ApplyOptions(opts)
				require.NotNil(t, o.Preconditions)
				require.Equal(t, target.UID, *o.Preconditions.UID)
				require.Equal(t, target.ResourceVersion, *o.Preconditions.ResourceVersion)
				return conflict
			},
		}).Build()

	r := NewReconciler(c, record.NewFakeRecorder(10))
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fe)}
	_, err := r.Reconcile(t.Context(), req)
	require.ErrorIs(t, err, conflict)
	var got v1alpha1.FieldExport
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, &got))
	assert.Contains(t, got.Finalizers, finalizerName)
}

func TestCleanupLeavesPreexistingEmptyTarget(t *testing.T) {
	t.Parallel()
	fe := targetExport(v1alpha1.FieldExportTargetConfigMap)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: fe.Namespace, Labels: map[string]string{managedByLabel: managedByValue}},
	}
	c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).WithObjects(cm).Build()
	r := NewReconciler(c, record.NewFakeRecorder(10))
	value := "managed"
	require.NoError(t, r.syncTarget(t.Context(), fe, &value))
	require.NoError(t, r.syncTarget(t.Context(), fe, nil))
	var got corev1.ConfigMap
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(cm), &got))
	assert.Empty(t, got.Data)
	assert.Empty(t, got.Annotations)
}
