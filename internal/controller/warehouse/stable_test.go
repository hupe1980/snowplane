package warehouse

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
	obj := newTestWH("stable", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt
	obs := successfulObservation()
	obj.Spec.Comment = testutil.Ptr("reviewed")
	obs.ShowOutput.Comment = "reviewed"
	obj.Spec.WarehouseSize = testutil.Ptr(api.WarehouseSizeXSmall)
	obs.ShowOutput.Size = "X-Small"
	obj.Spec.AutoResume = testutil.Ptr(false)
	obs.ShowOutput.AutoResume = false
	obj.Spec.AutoSuspend = testutil.Ptr(int32(0))
	obs.ShowOutput.AutoSuspend = 0
	obj.Spec.MaxConcurrencyLevel = testutil.Ptr(int32(8))
	obj.Spec.StatementQueuedTimeoutInSeconds = testutil.Ptr(int32(0))
	obj.Spec.StatementTimeoutInSeconds = testutil.Ptr(int32(172800))
	obj.Spec.EnableQueryAcceleration = testutil.Ptr(false)
	obj.Spec.QueryAccelerationMaxScaleFactor = testutil.Ptr(int32(8))
	obj.Spec.MinClusterCount = testutil.Ptr(int32(1))
	obj.Spec.MaxClusterCount = testutil.Ptr(int32(1))
	obj.Spec.ResourceMonitor = testutil.Ptr("Budget")
	obs.ShowOutput.ResourceMonitor = "Budget"
	obj.Spec.WarehouseType = testutil.Ptr(api.WarehouseType("STANDARD"))
	obj.Spec.ScalingPolicy = testutil.Ptr(api.ScalingPolicy("STANDARD"))
	reads, writes := 0, 0
	mock := &mockService{
		observeFn: func(context.Context, sf.AccountObjectIdentifier) (*sf.WarehouseObservation, error) {
			reads++
			return obs, nil
		},
		alterFn:  func(context.Context, sf.AlterWarehouseOptions) error { writes++; return nil },
		createFn: func(context.Context, sf.CreateWarehouseOptions) error { writes++; return nil },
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
}

func TestMonitorIdentifierCase(t *testing.T) {
	obj := newTestWH("monitor", "default")
	obj.Spec.ResourceMonitor = testutil.Ptr("Budget")
	obs := successfulObservation()
	obs.ShowOutput.ResourceMonitor = "BUDGET"
	changes := detectDrift(obj, obs)
	require.Len(t, changes.Changes, 1)
	opts := buildAlterOptions(obj, sf.NewAccountObjectIdentifier(obj.Spec.Name), obs)
	require.Equal(t, obj.Spec.ResourceMonitor, opts.ResourceMonitor)
}
