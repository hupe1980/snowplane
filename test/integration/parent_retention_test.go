//go:build integration

package integration

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/hupe1980/snowplane/internal/clients/snowflake"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

func TestParentRetentionAdmission(t *testing.T) {
	for _, kind := range []string{"database", "schema", "secondary", "shared"} {
		meta := metav1.ObjectMeta{Name: "retained-" + kind, Namespace: testNamespace}
		spec := api.CommonSpec{ProviderRef: api.ProviderReference{Name: "default"}}
		for _, policy := range []api.DeletionPolicy{"", api.DeletionPolicyDelete} {
			spec.DeletionPolicy = policy
			var obj client.Object
			switch kind {
			case "shared":
				obj = &api.SharedDatabase{ObjectMeta: meta, Spec: api.SharedDatabaseSpec{CommonSpec: spec, Name: "SHARED", FromShare: "ab67890.sales_s"}}
			case "secondary":
				obj = &api.SecondaryDatabase{ObjectMeta: meta, Spec: api.SecondaryDatabaseSpec{CommonSpec: spec, Name: "SECONDARY", AsReplicaOf: "myorg.myaccount.MY_PRIMARY_DB"}}
			case "schema":
				name := "PARENT"
				obj = &api.Schema{ObjectMeta: meta, Spec: api.SchemaSpec{CommonSpec: spec, Name: "CHILD", DatabaseName: &name}}
			default:
				obj = &api.Database{ObjectMeta: meta, Spec: api.DatabaseSpec{CommonSpec: spec, Name: "PARENT"}}
			}
			err := k8sClient.Create(ctx, obj, client.DryRunAll)
			if policy == "" {
				require.NoError(t, err)
				switch x := obj.(type) {
				case *api.SecondaryDatabase:
					require.Equal(t, api.DeletionPolicyOrphan, x.Spec.DeletionPolicy)
				case *api.SharedDatabase:
					require.Equal(t, api.DeletionPolicyOrphan, x.Spec.DeletionPolicy)
				case *api.Database:
					require.Equal(t, api.DeletionPolicyOrphan, x.Spec.DeletionPolicy)
				case *api.Schema:
					require.Equal(t, api.DeletionPolicyOrphan, x.Spec.DeletionPolicy)
				}
			} else {
				require.ErrorContains(t, err, "Only Orphan")
			}
		}
	}
}

func TestParentRetentionPruneOrders(t *testing.T) {
	for _, order := range []string{"parent-first", "child-first"} {
		t.Run(order, func(t *testing.T) {
			resetMocks()
			db, schema := "db-"+order, "schema-"+order
			setupReadyDatabaseAndSchema(t, db, "PRODUCT", schema, "ORDERS")
			var drops atomic.Int32
			dropDB := func(context.Context, snowflake.AccountObjectIdentifier) error { drops.Add(1); return nil }
			dropSchema := func(context.Context, snowflake.DatabaseObjectIdentifier) error { drops.Add(1); return nil }
			dbMockSvc.SetDrop(dropDB)
			dbMockSvc.SetDropCascade(dropDB)
			schemaMockSvc.SetDrop(dropSchema)
			schemaMockSvc.SetDropCascade(dropSchema)
			objects := []client.Object{newTestDatabase(db, "PRODUCT"), newTestSchema(schema, "ORDERS", db)}
			if order == "child-first" {
				slices.Reverse(objects)
			}
			for _, obj := range objects {
				key := client.ObjectKeyFromObject(obj)
				require.NoError(t, k8sClient.Get(ctx, key, obj))
				require.NotEmpty(t, obj.GetFinalizers())
				require.NoError(t, k8sClient.Delete(ctx, obj))
				require.Eventually(t, func() bool { return isDeleted(key, obj) }, defaultTimeout, defaultInterval)
				require.Zero(t, drops.Load())
			}
		})
	}
}
