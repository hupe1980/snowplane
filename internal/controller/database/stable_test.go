package database

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

func TestStableAdoption(t *testing.T) {
	obj := newTestDB("stable", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt
	obs := successfulObservation()
	obj.Spec.Comment = testutil.Ptr("reviewed")
	obs.ShowOutput.Comment = "reviewed"
	obj.Spec.DataRetentionTimeInDays = testutil.Ptr(int32(0))
	obs.Parameters.DataRetentionTimeInDays = testutil.Ptr(int32(0))
	obj.Spec.ReplaceInvalidCharacters = testutil.Ptr(false)
	obj.Spec.Catalog = testutil.Ptr("Catalog")
	obs.Parameters.Catalog = "Catalog"
	obj.Spec.ExternalVolume = testutil.Ptr("Archive")
	obs.Parameters.ExternalVolume = "Archive"
	obj.Spec.MaxDataExtensionTimeInDays = testutil.Ptr(int32(14))
	obj.Spec.DefaultDDLCollation = testutil.Ptr("en-ci")
	obs.Parameters.DefaultDDLCollation = "en-ci"
	obj.Spec.StorageSerializationPolicy = testutil.Ptr(api.StorageSerializationPolicy("COMPATIBLE"))
	obj.Spec.LogLevel = testutil.Ptr(api.LogLevel("OFF"))
	obj.Spec.MetricLevel = testutil.Ptr(api.MetricLevel("NONE"))
	obj.Spec.TraceLevel = testutil.Ptr(api.TraceLevel("OFF"))
	reads, writes := 0, 0
	mock := &mockService{
		observeFn: func(context.Context, sf.AccountObjectIdentifier) (*sf.DatabaseObservation, error) {
			reads++
			return obs, nil
		},
		alterFn:  func(context.Context, sf.AlterDatabaseOptions) error { writes++; return nil },
		createFn: func(context.Context, sf.CreateDatabaseOptions) error { writes++; return nil },
	}
	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
	req := testutil.ReconcileReq(obj.Name, obj.Namespace)
	run := func() {
		t.Helper()
		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)
		require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, obj))
		require.NotNil(t, obj.Status.Comparison)
	}
	for i := 1; i <= 3; i++ {
		run()
		require.Equal(t, "Match", obj.Status.Comparison.Outcome)
		require.True(t, conditions.IsTrue(obj, api.TypeReady), obj.Status.Conditions)
		require.Equal(t, i, reads)
		require.Zero(t, writes)
	}
	raw, err := json.Marshal(obj.Status.Comparison)
	require.NoError(t, err)
	require.LessOrEqual(t, len(raw), 4096)
	t.Logf("%d bytes, %d observations, %d mutations", len(raw), reads, writes)
	// An adopted field cannot be reset when its default is unproven.
	obj.Generation++
	obj.Spec.Comment = nil
	require.NoError(t, r.Client.Update(t.Context(), obj))
	run()
	require.Equal(t, "Incomplete", obj.Status.Comparison.Outcome)
	require.False(t, conditions.IsTrue(obj, api.TypeReady))
	require.Zero(t, writes)
}
