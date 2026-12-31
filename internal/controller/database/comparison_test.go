package database

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"k8s.io/client-go/tools/record"

	"github.com/stretchr/testify/require"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

func TestVerificationNeverReplays(t *testing.T) {
	for _, scenario := range []string{"converges", "stale", "new intent", "observe", "missing parameter"} {
		t.Run(scenario, func(t *testing.T) {
			db := newTestDB("mydb", "default")
			db.Finalizers = []string{finalizerName}
			db.Spec.Comment = testutil.Ptr("desired")
			obs := successfulObservation()
			calls, reads := 0, 0
			if scenario == "observe" {
				db.Spec.ManagementPolicies.ObserveOnly = testutil.Ptr(true)
			}
			if scenario == "missing parameter" {
				db.Spec.DataRetentionTimeInDays = testutil.Ptr(int32(0))
				obs.Parameters = nil
			}
			mock := &mockService{
				observeFn: func(context.Context, sf.AccountObjectIdentifier) (*sf.DatabaseObservation, error) {
					reads++
					return obs, nil
				},
				alterFn: func(context.Context, sf.AlterDatabaseOptions) error { calls++; return nil },
			}
			r := newTestReconciler(mock, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
			if scenario != "observe" {
				testutil.BindManaged(t, r.Client, db, r.Adapter)
			}
			req := testutil.ReconcileReq("mydb", "default")
			run := func() {
				_, err := r.Reconcile(t.Context(), req)
				require.NoError(t, err)
				require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
				require.NotNil(t, db.Status.Comparison)
			}
			run()
			if scenario == "observe" || scenario == "missing parameter" {
				require.Zero(t, calls)
				require.Equal(t, 1, reads)
				if scenario == "observe" {
					require.Equal(t, "Change", db.Status.Comparison.Outcome)
					require.Nil(t, db.Status.Binding)
				} else {
					require.Equal(t, "Incomplete", db.Status.Comparison.Outcome)
				}
				return
			}
			require.Equal(t, api.BindingVerifying, db.Status.Binding.Phase)
			require.False(t, conditions.IsTrue(db, api.TypeReady))
			require.Empty(t, db.Status.LastAppliedSpecHash)
			require.Equal(t, 2, reads)
			switch scenario {
			case "new intent":
				db.Generation++
				db.Spec.Comment = testutil.Ptr("new")
				require.NoError(t, r.Client.Update(t.Context(), db))
				_, err := r.Reconcile(t.Context(), req)
				require.NoError(t, err)
				require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
				require.Equal(t, api.BindingHeld, db.Status.Binding.Phase)
			case "stale":
				for range 4 {
					run()
				}
				require.Equal(t, api.BindingHeld, db.Status.Binding.Phase)
				require.Empty(t, db.Status.LastAppliedSpecHash)
			default:
				obs.ShowOutput.Comment = "desired"
				run()
				require.Equal(t, api.BindingManaged, db.Status.Binding.Phase)
				require.True(t, conditions.IsTrue(db, api.TypeReady))
				require.Equal(t, "Match", db.Status.Comparison.Outcome)
				require.NotEmpty(t, db.Status.LastAppliedSpecHash)
			}
			require.Equal(t, 1, calls)
		})
	}
}

func TestComparisonErrorRedaction(t *testing.T) {
	db := newTestDB("mydb", "default")
	db.Finalizers = []string{finalizerName}
	db.Spec.ManagementPolicies.ObserveOnly = testutil.Ptr(true)
	db.Status.Comparison = &api.Comparison{Outcome: "Match", ObservedGeneration: db.Generation}
	mock := &mockService{observeFn: func(context.Context, sf.AccountObjectIdentifier) (*sf.DatabaseObservation, error) {
		return nil, errors.New("upstream-private-canary")
	}}
	r := newTestReconciler(mock, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
	req := testutil.ReconcileReq("mydb", "default")
	_, err := r.Reconcile(t.Context(), req)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-canary")
	got := &api.Database{}
	require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, got))
	require.Nil(t, got.Status.Comparison)
	require.NotContains(t, fmt.Sprint(got.Status.Conditions), "private-canary")
	events := testutil.DrainEvents(r.Recorder.(*record.FakeRecorder))
	require.NotEmpty(t, events)
	require.NotContains(t, fmt.Sprint(events), "private-canary")
}

func TestVerificationPolicyChange(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint("lost reply=", lost), func(t *testing.T) {
			db := newTestDB("review", "default")
			db.Finalizers = []string{finalizerName}
			db.Spec.Comment = testutil.Ptr("desired")
			db.Status.LastAppliedSpecHash = "old-baseline"
			writes := 0
			mock := &mockService{
				observeFn: func(context.Context, sf.AccountObjectIdentifier) (*sf.DatabaseObservation, error) {
					return successfulObservation(), nil
				},
				alterFn: func(context.Context, sf.AlterDatabaseOptions) error {
					writes++
					if lost {
						return errors.New("private-alter-canary")
					}
					return nil
				},
			}
			r := newTestReconciler(mock, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
			testutil.BindManaged(t, r.Client, db, r.Adapter)
			req := testutil.ReconcileReq(db.Name, db.Namespace)
			_, err := r.Reconcile(t.Context(), req)
			if lost {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "private-alter-canary")
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
			db.Generation++
			db.Spec.ManagementPolicies.ObserveOnly = testutil.Ptr(true)
			require.NoError(t, r.Client.Update(t.Context(), db))
			for range 2 {
				_, err := r.Reconcile(t.Context(), req)
				require.NoError(t, err)
				require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
				require.False(t, conditions.IsTrue(db, api.TypeReady))
				require.Equal(t, "old-baseline", db.Status.LastAppliedSpecHash)
			}
			require.Equal(t, 1, writes)
		})
	}
}
