package refresolver

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

type indexManager struct {
	ctrl.Manager
	indices map[string]client.IndexerFunc
}

func (m *indexManager) GetFieldIndexer() client.FieldIndexer { return m }
func (m *indexManager) GetClient() client.Client             { return nil }

func (m *indexManager) IndexField(_ context.Context, _ client.Object, field string, index client.IndexerFunc) error {
	m.indices[field] = index
	return nil
}

func TestWatchScopeRoutesNamespaceQualifiedChildren(t *testing.T) {
	t.Parallel()
	mgr := &indexManager{indices: make(map[string]client.IndexerFunc)}
	setup := WatchScope(&v1alpha1.Table{}, &v1alpha1.TableList{})
	require.NoError(t, setup(t.Context(), mgr, &builder.Builder{}))
	require.Len(t, mgr.indices, 2)

	local := &v1alpha1.Table{}
	local.Namespace, local.Name = "tenant", "local"
	local.Spec.DatabaseRef = &v1alpha1.ObjectReference{Name: "shared"}
	local.Spec.SchemaRef = &v1alpha1.ObjectReference{Name: "schema", Namespace: "platform"}
	remote := local.DeepCopy()
	remote.Name = "cross-namespace"
	remote.Spec.DatabaseRef.Namespace = "platform"
	other := local.DeepCopy()
	other.Namespace = "other"

	const field = ".spec.databaseRef.name"
	require.Equal(t, []string{"platform/schema"}, mgr.indices[".spec.schemaRef.name"](local))
	c := fake.NewClientBuilder().WithScheme(testScheme()).
		WithIndex(&v1alpha1.Table{}, field, mgr.indices[field]).
		WithObjects(local, remote, other).Build()
	mapDatabase := MapByFieldIndex(c, func() client.ObjectList { return &v1alpha1.TableList{} }, field, "listing dependent tables")
	db := &v1alpha1.Database{}
	db.Name = "shared"
	for _, tc := range []struct {
		namespace string
		child     *v1alpha1.Table
	}{{"tenant", local}, {"platform", remote}, {"other", other}} {
		db.Namespace = tc.namespace
		require.Equal(t, []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(tc.child)}}, mapDatabase(t.Context(), db))
	}
	db.Namespace = "unrelated"
	require.Empty(t, mapDatabase(t.Context(), db))
}

func TestReferenceKeysHandlesOptionalAndMultipleReferences(t *testing.T) {
	t.Parallel()
	keys := ReferenceKeys("default", nil, &v1alpha1.ObjectReference{},
		&v1alpha1.ObjectReference{Name: "integration"}, &v1alpha1.ObjectReference{Namespace: "alt", Name: "integration"})
	require.Equal(t, []string{"default/integration", "alt/integration"}, keys)
}

func TestDependencyChangedFiltersStatusHeartbeats(t *testing.T) {
	t.Parallel()
	p := dependencyChanged()
	db := &v1alpha1.Database{}
	conditions.SetReady(db, "ready")
	require.False(t, p.Create(event.CreateEvent{Object: db, IsInInitialList: true}))
	require.True(t, p.Create(event.CreateEvent{Object: db}))
	require.True(t, p.Delete(event.DeleteEvent{Object: db}))

	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.Database)
		want   bool
	}{
		{"resourceVersion", func(next *v1alpha1.Database) { next.ResourceVersion = "42" }, false},
		{"ready message", func(next *v1alpha1.Database) { conditions.SetReady(next, "still ready") }, false},
		{"not ready", func(next *v1alpha1.Database) { conditions.SetNotReady(next, "Unavailable", "gone") }, true},
		{"generation", func(next *v1alpha1.Database) { next.Generation++ }, true},
		{"identity", func(next *v1alpha1.Database) { next.Status.FullyQualifiedName = "new" }, true},
		{"replacement", func(next *v1alpha1.Database) { next.UID = "new-uid" }, true},
		{"deleting", func(next *v1alpha1.Database) { now := metav1.Now(); next.DeletionTimestamp = &now }, true},
	} {
		next := db.DeepCopy()
		tc.change(next)
		require.Equal(t, tc.want, p.Update(event.UpdateEvent{ObjectOld: db, ObjectNew: next}), tc.name)
	}
	db.Generation++
	fresh := db.DeepCopy()
	conditions.SetReady(fresh, "current generation")
	require.True(t, p.Update(event.UpdateEvent{ObjectOld: db, ObjectNew: fresh}))
	rotated := db.DeepCopy()
	rotated.Status.Source = &v1alpha1.ObservationSource{CredentialVersion: "new"}
	require.True(t, p.Update(event.UpdateEvent{ObjectOld: db, ObjectNew: rotated}))
	require.False(t, p.Update(event.UpdateEvent{ObjectOld: rotated, ObjectNew: rotated.DeepCopy()}))
	pc := &v1alpha1.ProviderConfig{}
	next := pc.DeepCopy()
	next.Status.CredentialVersion = "uid/1"
	require.True(t, p.Update(event.UpdateEvent{ObjectOld: pc, ObjectNew: next}))
	require.False(t, p.Update(event.UpdateEvent{ObjectOld: next, ObjectNew: next.DeepCopy()}))
	next = pc.DeepCopy()
	next.Status.ObservedGeneration++
	require.True(t, p.Update(event.UpdateEvent{ObjectOld: pc, ObjectNew: next}))
}

func TestEnqueueByKeyMapsUpdateOnce(t *testing.T) {
	t.Parallel()
	pc := &v1alpha1.ProviderConfig{}
	next := pc.DeepCopy()
	next.Generation++
	calls := 0
	h := EnqueueByKey(func(_ context.Context, obj client.Object) []reconcile.Request {
		calls++
		require.Same(t, next, obj)
		return []reconcile.Request{{}}
	})
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	defer q.ShutDown()
	h.Update(t.Context(), event.UpdateEvent{ObjectOld: pc, ObjectNew: next}, q)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, q.Len())
}
