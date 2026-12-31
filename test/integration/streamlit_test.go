//go:build integration

package integration

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

func TestStreamlit_CreateLifecycle(t *testing.T) {
	resetMocks()

	dbK8s := "streamlit-create-db"
	sfDB := "STREAMLIT_CREATE_DB"
	schemaK8s := "streamlit-create-schema"
	sfSchema := "STREAMLIT_CREATE_SCHEMA"
	stK8s := "streamlit-create-test"
	sfSt := "STREAMLIT_CREATE_TEST"

	setupReadyDatabaseAndSchema(t, dbK8s, sfDB, schemaK8s, sfSchema)

	var created atomic.Bool

	streamlitMockSvc.SetObserve(func(_ context.Context, id snowflake.SchemaObjectIdentifier) (*snowflake.StreamlitObservation, error) {
		if created.Load() {
			return streamlitObservation(sfSt, sfDB, sfSchema, "SYSADMIN", "main.py"), nil
		}

		return &snowflake.StreamlitObservation{Exists: false}, nil
	})

	streamlitMockSvc.SetCreate(func(_ context.Context, opts snowflake.CreateStreamlitOptions) error {
		assert.Equal(t, sfSt, opts.Name.Name())
		assert.Equal(t, sfDB, opts.Name.DatabaseName())
		assert.Equal(t, sfSchema, opts.Name.SchemaName())
		assert.NotNil(t, opts.MainFile)
		assert.Equal(t, "main.py", *opts.MainFile)
		created.Store(true)

		return nil
	})

	st := newTestStreamlit(stK8s, sfSt, dbK8s, schemaK8s)
	require.NoError(t, k8sClient.Create(ctx, st))

	key := types.NamespacedName{Name: stK8s, Namespace: testNamespace}

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		if err := k8sClient.Get(ctx, key, &obj); err != nil {
			return false
		}

		return conditions.IsTrue(&obj, snowplanev1alpha1.TypeReady) &&
			conditions.IsTrue(&obj, snowplanev1alpha1.TypeSynced)
	}, defaultTimeout, defaultInterval, "streamlit should become Ready")

	var result snowplanev1alpha1.Streamlit
	require.NoError(t, k8sClient.Get(ctx, key, &result))

	assert.True(t, created.Load())
	assert.Equal(t, sfSt, result.Status.ShowOutput.Name)
	assert.Equal(t, sfDB, result.Status.DatabaseName)
	assert.Equal(t, sfSchema, result.Status.SchemaName)
	assert.Equal(t, "SYSADMIN", result.Status.ShowOutput.Owner)
	assert.NotEmpty(t, result.Status.FullyQualifiedName)
	assert.NotEmpty(t, result.Status.LastAppliedSpecHash)
	assert.Equal(t, result.Generation, result.Status.ObservedGeneration)
	assert.Contains(t, result.Finalizers, "snowplane.hupe1980.github.io/streamlit")

	refCond := conditions.Get(&result, snowplanev1alpha1.TypeReferencesResolved)
	assert.NotNil(t, refCond)
	assert.Equal(t, metav1.ConditionTrue, refCond.Status)

	// Cleanup
	streamlitMockSvc.SetDrop(func(_ context.Context, _ snowflake.SchemaObjectIdentifier) error { return nil })
	require.NoError(t, k8sClient.Delete(ctx, &result))

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		return isDeleted(key, &obj)
	}, defaultTimeout, defaultInterval, "streamlit should be cleaned up")
}

func TestStreamlit_DeleteWithOrphanPolicy(t *testing.T) {
	resetMocks()

	dbK8s := "streamlit-orphan-db"
	sfDB := "STREAMLIT_ORPHAN_DB"
	schemaK8s := "streamlit-orphan-schema"
	sfSchema := "STREAMLIT_ORPHAN_SCHEMA"
	stK8s := "streamlit-orphan-test"
	sfSt := "STREAMLIT_ORPHAN_TEST"

	setupReadyDatabaseAndSchema(t, dbK8s, sfDB, schemaK8s, sfSchema)

	var (
		created atomic.Bool
		dropped atomic.Bool
	)

	streamlitMockSvc.SetObserve(func(_ context.Context, _ snowflake.SchemaObjectIdentifier) (*snowflake.StreamlitObservation, error) {
		if created.Load() {
			return streamlitObservation(sfSt, sfDB, sfSchema, "SYSADMIN", "main.py"), nil
		}

		return &snowflake.StreamlitObservation{Exists: false}, nil
	})

	streamlitMockSvc.SetCreate(func(_ context.Context, _ snowflake.CreateStreamlitOptions) error {
		created.Store(true)
		return nil
	})

	streamlitMockSvc.SetDrop(func(_ context.Context, _ snowflake.SchemaObjectIdentifier) error {
		dropped.Store(true)
		return nil
	})

	st := newTestStreamlit(stK8s, sfSt, dbK8s, schemaK8s)
	st.Spec.DeletionPolicy = snowplanev1alpha1.DeletionPolicyOrphan
	require.NoError(t, k8sClient.Create(ctx, st))

	key := types.NamespacedName{Name: stK8s, Namespace: testNamespace}

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		if err := k8sClient.Get(ctx, key, &obj); err != nil {
			return false
		}

		return conditions.IsTrue(&obj, snowplanev1alpha1.TypeReady)
	}, defaultTimeout, defaultInterval)

	var current snowplanev1alpha1.Streamlit
	require.NoError(t, k8sClient.Get(ctx, key, &current))
	require.NoError(t, k8sClient.Delete(ctx, &current))

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		return isDeleted(key, &obj)
	}, defaultTimeout, defaultInterval)

	assert.False(t, dropped.Load(), "Snowflake DROP should not be called with Orphan policy")
}

func TestStreamlit_UpdateComment(t *testing.T) {
	resetMocks()

	dbK8s := "streamlit-alter-db"
	sfDB := "STREAMLIT_ALTER_DB"
	schemaK8s := "streamlit-alter-schema"
	sfSchema := "STREAMLIT_ALTER_SCHEMA"
	stK8s := "streamlit-alter-test"
	sfSt := "STREAMLIT_ALTER_TEST"

	setupReadyDatabaseAndSchema(t, dbK8s, sfDB, schemaK8s, sfSchema)

	var (
		created    atomic.Bool
		altered    atomic.Bool
		curComment atomic.Value
	)

	curComment.Store("")

	streamlitMockSvc.SetObserve(func(_ context.Context, _ snowflake.SchemaObjectIdentifier) (*snowflake.StreamlitObservation, error) {
		if created.Load() {
			obs := streamlitObservation(sfSt, sfDB, sfSchema, "SYSADMIN", "main.py")
			obs.ShowOutput.Comment = curComment.Load().(string)

			return obs, nil
		}

		return &snowflake.StreamlitObservation{Exists: false}, nil
	})

	streamlitMockSvc.SetCreate(func(_ context.Context, opts snowflake.CreateStreamlitOptions) error {
		created.Store(true)
		if opts.Comment != nil {
			curComment.Store(*opts.Comment)
		}

		return nil
	})

	streamlitMockSvc.SetAlter(func(_ context.Context, opts snowflake.AlterStreamlitOptions) error {
		if opts.Comment != nil {
			curComment.Store(*opts.Comment)
			altered.Store(true)
		}

		return nil
	})

	st := newTestStreamlit(stK8s, sfSt, dbK8s, schemaK8s)
	initComment := "initial streamlit comment"
	st.Spec.Comment = &initComment
	f := false
	st.Spec.ManagementPolicies.CreateOrAlter = &f

	require.NoError(t, k8sClient.Create(ctx, st))

	key := types.NamespacedName{Name: stK8s, Namespace: testNamespace}

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		if err := k8sClient.Get(ctx, key, &obj); err != nil {
			return false
		}

		return conditions.IsTrue(&obj, snowplanev1alpha1.TypeReady)
	}, defaultTimeout, defaultInterval)

	// Update comment
	var current snowplanev1alpha1.Streamlit
	require.NoError(t, k8sClient.Get(ctx, key, &current))

	newComment := "updated streamlit comment"
	current.Spec.Comment = &newComment
	require.NoError(t, k8sClient.Update(ctx, &current))

	require.Eventually(t, func() bool {
		return altered.Load()
	}, defaultTimeout, defaultInterval, "ALTER should have been called")

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		if err := k8sClient.Get(ctx, key, &obj); err != nil {
			return false
		}

		return obj.Status.ShowOutput != nil && obj.Status.ShowOutput.Comment == "updated streamlit comment"
	}, defaultTimeout, defaultInterval, "status should reflect updated comment")

	// Cleanup
	streamlitMockSvc.SetDrop(func(_ context.Context, _ snowflake.SchemaObjectIdentifier) error { return nil })
	require.NoError(t, k8sClient.Get(ctx, key, &current))
	require.NoError(t, k8sClient.Delete(ctx, &current))

	require.Eventually(t, func() bool {
		var obj snowplanev1alpha1.Streamlit
		return isDeleted(key, &obj)
	}, defaultTimeout, defaultInterval)
}

func TestStreamlit_SourceIsCreationOnly(t *testing.T) {
	ctx := t.Context()
	st := newTestStreamlit("streamlit-source-once", "SOURCE_ONCE", "db", "schema")
	st.Spec.From = ptr("@STAGE/reviewed")
	st.Spec.Paused = true
	require.NoError(t, k8sClient.Create(ctx, st))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), st) })
	for _, change := range []*string{nil, ptr("@STAGE/other")} {
		updated := st.DeepCopy()
		updated.Spec.From = change
		err := k8sClient.Patch(ctx, updated, client.MergeFrom(st))
		require.True(t, apierrors.IsInvalid(err), "expected immutable source validation, got %v", err)
		require.ErrorContains(t, err, "spec.from is immutable")
	}
}

// Withdraw managed egress only after a conclusive observation. Mark the
// change verified only when a second read confirms the removal.
func TestStreamlitWithdrawAccess(t *testing.T) {
	resetMocks()
	const database, schema, appName = "ST_ACCESS_DB", "ST_ACCESS_SCHEMA", "SALES"
	setupReadyDatabaseAndSchema(t, "st-access-db", database, "st-access-schema", schema)
	app := newTestStreamlit("st-access", appName, "st-access-db", "st-access-schema")
	app.Spec.ExternalAccessIntegrations = []string{"Egress"}
	key := client.ObjectKeyFromObject(app)
	var created, blocked, cleared atomic.Bool
	var writes atomic.Int32
	streamlitMockSvc.SetCreate(func(_ context.Context, opts snowflake.CreateStreamlitOptions) error {
		assert.Equal(t, []string{"Egress"}, opts.ExternalAccessIntegrations)
		created.Store(true)
		return nil
	})
	streamlitMockSvc.SetObserve(func(_ context.Context, _ snowflake.SchemaObjectIdentifier) (*snowflake.StreamlitObservation, error) {
		if !created.Load() {
			return &snowflake.StreamlitObservation{}, nil
		}
		obs := streamlitObservation(appName, database, schema, "APP_OWNER", "main.py")
		switch {
		case blocked.Load():
			obs.DescribeOutput.ExternalAccessState = snowplanev1alpha1.StreamlitAccessSecrets
		case cleared.Load():
			obs.DescribeOutput.ExternalAccessState = snowplanev1alpha1.StreamlitAccessNone
		default:
			obs.DescribeOutput.ExternalAccessState = snowplanev1alpha1.StreamlitAccessIntegrations
			obs.DescribeOutput.ExternalAccessIntegrations = []string{"Egress"}
		}
		return obs, nil
	})
	streamlitMockSvc.SetAlter(func(_ context.Context, opts snowflake.AlterStreamlitOptions) error {
		writes.Add(1)
		assert.Equal(t, []string{"EXTERNAL_ACCESS_INTEGRATIONS"}, opts.UnsetFields)
		assert.Nil(t, opts.MainFile)
		cleared.Store(true)
		return nil
	})
	require.NoError(t, k8sClient.Create(ctx, app))
	t.Cleanup(func() {
		require.NoError(t, k8sClient.Delete(ctx, app))
		require.Eventually(t, func() bool { return isDeleted(key, &snowplanev1alpha1.Streamlit{}) }, defaultTimeout, defaultInterval)
	})
	wait := func(generation int64, outcome string) *snowplanev1alpha1.Streamlit {
		t.Helper()
		var current snowplanev1alpha1.Streamlit
		require.Eventually(t, func() bool {
			if k8sClient.Get(ctx, key, &current) != nil {
				return false
			}
			c := current.Status.Comparison
			return c != nil && c.ObservedGeneration == generation && c.Outcome == outcome && conditions.IsTrue(&current, snowplanev1alpha1.TypeReady) == (outcome == "Match")
		}, defaultTimeout, defaultInterval)
		return &current
	}
	current := wait(app.Generation, "Match")
	require.Contains(t, current.Status.TrackedParameters, "EXTERNAL_ACCESS_INTEGRATIONS")
	blocked.Store(true)
	current.Spec.ExternalAccessIntegrations = nil
	current.Spec.MainFile = nil
	require.NoError(t, k8sClient.Update(ctx, current))
	current = wait(current.Generation, "Incomplete")
	require.Equal(t, snowplanev1alpha1.StreamlitAccessSecrets, current.Status.DescribeOutput.ExternalAccessState)
	require.Equal(t, []string{"spec.externalAccessIntegrations"}, current.Status.Comparison.Fields)
	require.Zero(t, writes.Load())
	blocked.Store(false)
	// A new desired generation wakes the pending comparison immediately.
	current.Spec.MainFile = new("main.py")
	require.NoError(t, k8sClient.Update(ctx, current))
	current = wait(current.Generation, "Match")
	require.NotContains(t, current.Status.TrackedParameters, "EXTERNAL_ACCESS_INTEGRATIONS")
	require.Equal(t, int32(1), writes.Load())
}
