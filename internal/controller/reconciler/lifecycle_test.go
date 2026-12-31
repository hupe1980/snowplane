package reconciler_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

func TestRejectedClaimCannotDrop(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newTestDB()
	db.Finalizers = []string{"snowplane.test/database", "other.test/protect"}
	db.Annotations = map[string]string{api.AnnotationCreationInitiated: "true"}
	db.Status.ObservedGeneration = 1
	adapter := &mockAdapter{
		observeFn: func(context.Context, any, reconciler.Identifier) (*reconciler.Observation[any], error) {
			return &reconciler.Observation[any]{Exists: true}, nil
		},
		dropFn: func(context.Context, any, reconciler.Identifier) error { t.Fatal("unowned drop"); return nil },
	}
	r := newTestReconciler(adapter, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
	req := reconcileReq()
	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, r.Client.Get(ctx, req.NamespacedName, db))
	require.Equal(t, api.ReasonResourceExists, conditions.Get(db, api.TypeReady).Reason)
	require.Nil(t, db.Status.Binding)
	require.NoError(t, r.Client.Delete(ctx, db))
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, r.Client.Get(ctx, req.NamespacedName, db))
	require.Equal(t, []string{"other.test/protect"}, db.Finalizers)
}

func TestRetentionBeforeDependencies(t *testing.T) {
	for _, policy := range []string{"observe", "orphan", "abandon"} {
		t.Run(policy, func(t *testing.T) {
			db := newTestDB()
			db.Finalizers = []string{"snowplane.test/database"}
			db.Status.Binding = managedBinding()
			db.Spec.Paused = true
			now := metav1.Now()
			db.DeletionTimestamp = &now
			switch policy {
			case "observe":
				db.Spec.ManagementPolicies.ObserveOnly = testutil.Ptr(true)
			case "orphan":
				db.Spec.DeletionPolicy = api.DeletionPolicyOrphan
			case "abandon":
				db.Annotations = map[string]string{api.AnnotationAbandonOnDelete: "true"}
			}
			r := newTestReconciler(&mockAdapter{preReconcileFn: func(context.Context, *api.Database) error { t.Fatal("unnecessary dependency lookup"); return nil }}, db)
			_, err := r.Reconcile(t.Context(), reconcileReq())
			require.NoError(t, err)
			require.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(db), db)))
		})
	}
}

func managedBinding() *api.ResourceBinding {
	return &api.ResourceBinding{Origin: "Create", Account: "acct", Region: "us-east-1", Identifier: "test-id", Phase: api.BindingManaged}
}

func TestChangedTargetBlocksMutation(t *testing.T) {
	for _, deleting := range []bool{false, true} {
		db := newTestDB()
		db.Status.Binding = managedBinding()
		db.Status.Binding.Account = "other"
		db.Finalizers = []string{"snowplane.test/database"}
		if deleting {
			now := metav1.Now()
			db.DeletionTimestamp = &now
		}
		r := newTestReconciler(&mockAdapter{
			dropFn: func(context.Context, any, reconciler.Identifier) error { t.Fatal("wrong account"); return nil },
			createFn: func(context.Context, any, *api.Database, reconciler.Identifier) error {
				t.Fatal("wrong account")
				return nil
			},
		}, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
		_, err := r.Reconcile(t.Context(), reconcileReq())
		require.NoError(t, err)
		require.NoError(t, r.Client.Get(t.Context(), reconcileReq().NamespacedName, db))
		require.Equal(t, api.ReasonConflictDetected, conditions.Get(db, api.TypeReady).Reason)
		require.Contains(t, db.Finalizers, "snowplane.test/database")
	}
}

func TestAcknowledgedWriteWaitsForVisibility(t *testing.T) {
	db := newTestDB()
	db.Finalizers = []string{"snowplane.test/database"}
	attempts := 0
	visible := false
	adapter := &mockAdapter{
		observeFn: func(context.Context, any, reconciler.Identifier) (*reconciler.Observation[any], error) {
			return &reconciler.Observation[any]{Exists: visible}, nil
		},
		createFn: func(context.Context, any, *api.Database, reconciler.Identifier) error { attempts++; return nil },
	}
	req := reconcileReq()
	for i := range 3 {
		r := newTestReconciler(adapter, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
		visible = i == 2
		result, err := r.Reconcile(t.Context(), req)
		require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
		require.NotNil(t, db.Status.Binding)
		if !visible {
			if i == 0 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Positive(t, result.RequeueAfter)
			}
			require.Equal(t, api.BindingCreated, db.Status.Binding.Phase)
		} else {
			require.NoError(t, err)
			require.Equal(t, api.BindingManaged, db.Status.Binding.Phase)
		}
		require.Equal(t, 1, attempts)
	}
}

func TestObservationDoesNotAuthorizeUpdates(t *testing.T) {
	db := newTestDB()
	db.Finalizers = []string{"snowplane.test/database"}
	db.Spec.ManagementPolicies.ObserveOnly = testutil.Ptr(true)
	adapter := &mockAdapter{
		observeFn: func(context.Context, any, reconciler.Identifier) (*reconciler.Observation[any], error) {
			return &reconciler.Observation[any]{Exists: true}, nil
		},
		buildAlterOptsFn: func(context.Context, *api.Database, reconciler.Identifier, *reconciler.Observation[any]) (reconciler.AlterOptions, error) {
			t.Fatal("unapproved update")
			return nil, nil
		},
	}
	r := newTestReconciler(adapter, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
	req := reconcileReq()
	_, err := r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
	require.True(t, conditions.IsTrue(db, api.TypeReady))
	db.Spec.ManagementPolicies.ObserveOnly = nil
	require.NoError(t, r.Client.Update(t.Context(), db))
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
	require.Equal(t, api.ReasonResourceExists, conditions.Get(db, api.TypeReady).Reason)
	require.Nil(t, db.Status.Binding)
}

func TestFailedAlterVerificationIsNotReady(t *testing.T) {
	t.Parallel()
	db := newTestDB()
	db.Finalizers = []string{"snowplane.test/database"}
	db.Status.Binding = managedBinding()
	db.Status.ObservedGeneration = 1
	altered := false
	adapter := &mockAdapter{
		observeFn: func(context.Context, any, reconciler.Identifier) (*reconciler.Observation[any], error) {
			return &reconciler.Observation[any]{Exists: !altered}, nil
		},
		buildAlterOptsFn: func(context.Context, *api.Database, reconciler.Identifier, *reconciler.Observation[any]) (reconciler.AlterOptions, error) {
			return &mockAlterOpts{hasChanges: true}, nil
		},
		alterFn: func(context.Context, any, reconciler.AlterOptions) error {
			altered = true
			return nil
		},
	}
	r := newTestReconciler(adapter, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
	_, err := r.Reconcile(t.Context(), reconcileReq())
	require.ErrorContains(t, err, "no longer visible")
	require.True(t, altered)
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(db), db))
	require.Equal(t, metav1.ConditionFalse, conditions.Get(db, api.TypeReady).Status)
}

func TestAcquisitionFences(t *testing.T) {
	for _, tc := range []string{"adopt missing", "lost visibility", "uncertain create", "lost race", "legacy", "exclusive", "unknown", "ambiguous"} {
		t.Run(tc, func(t *testing.T) {
			db := newTestDB()
			db.Finalizers = []string{"snowplane.test/database"}
			visible := false
			writes := 0
			switch tc {
			case "adopt missing":
				db.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt
			case "lost visibility", "ambiguous":
				db.Status.Binding = managedBinding()
			case "legacy", "unknown":
				db.Status.Binding = &api.ResourceBinding{Account: "acct", Region: "us-east-1", Identifier: "test-id", Phase: api.BindingManaged}
				visible = true
				if tc == "unknown" {
					db.Status.Binding.Phase = "bogus"
				}
			case "exclusive":
				db.Spec.ManagementPolicies.CreateOrAlter = testutil.Ptr(true)
			}
			a := &mockAdapter{supportsCreateOrAlter: true, observeFn: func(context.Context, any, reconciler.Identifier) (*reconciler.Observation[any], error) {
				if tc == "ambiguous" && !visible {
					return nil, snowflake.ErrInconclusiveObservation
				}
				return &reconciler.Observation[any]{Exists: visible}, nil
			}, createFn: func(_ context.Context, _ any, obj *api.Database, _ reconciler.Identifier) error {
				writes++
				if tc == "lost race" {
					return snowflake.ErrObjectAlreadyExists
				}
				if tc == "exclusive" {
					require.False(t, *obj.Spec.ManagementPolicies.CreateOrAlter)
					visible = true
					return nil
				}
				return context.DeadlineExceeded
			}, dropFn: func(context.Context, any, reconciler.Identifier) error { t.Fatal("unconfirmed drop"); return nil }}
			req := reconcileReq()
			for i := range 2 {
				r := newTestReconciler(a, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
				_, _ = r.Reconcile(t.Context(), req)
				require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
				if i == 0 && tc != "adopt missing" {
					visible = true
				}
				if tc == "uncertain create" {
					visible = false
				}
			}
			if tc == "exclusive" {
				require.True(t, *db.Spec.ManagementPolicies.CreateOrAlter)
				require.Equal(t, 1, writes)
				return
			}
			if tc == "uncertain create" || tc == "lost race" {
				require.Equal(t, 1, writes)
			} else {
				require.Zero(t, writes)
			}
			require.Equal(t, metav1.ConditionFalse, conditions.Get(db, api.TypeReady).Status)
			if tc == "adopt missing" {
				require.Nil(t, db.Status.Binding)
				return
			}
			r := newTestReconciler(a, db, testutil.NewTestPC("default"), testutil.NewTestSecret("default"))
			require.NoError(t, r.Client.Delete(t.Context(), db))
			_, _ = r.Reconcile(t.Context(), req)
			require.NoError(t, r.Client.Get(t.Context(), req.NamespacedName, db))
			require.Contains(t, db.Finalizers, "snowplane.test/database")
		})
	}
}
