//go:build integration

package integration

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// --------------------------------------------------------------------------
// Generic pointer helper
// --------------------------------------------------------------------------

func ptr[T any](v T) *T { return &v }

// --------------------------------------------------------------------------
// CR factory helpers — construct CRs with sensible defaults
// --------------------------------------------------------------------------

// newTestDatabase creates a Database CR with sensible defaults for integration tests.
func newTestDatabase(name, sfName string) *snowplanev1alpha1.Database {
	return &snowplanev1alpha1.Database{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.DatabaseSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name: sfName,
		},
	}
}

// newTestSchema creates a Schema CR referencing a Database for integration tests.
func newTestSchema(name, sfName, dbRefName string) *snowplanev1alpha1.Schema {
	return &snowplanev1alpha1.Schema{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.SchemaSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:        sfName,
			DatabaseRef: &snowplanev1alpha1.ObjectReference{Name: dbRefName},
		},
	}
}

// newTestTable creates a Table CR referencing a Database and Schema for integration tests.
func newTestTable(name, sfName, dbRefName, schemaRefName string) *snowplanev1alpha1.Table {
	return &snowplanev1alpha1.Table{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.TableSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:        sfName,
			DatabaseRef: &snowplanev1alpha1.ObjectReference{Name: dbRefName},
			SchemaRef:   &snowplanev1alpha1.ObjectReference{Name: schemaRefName},
			Columns: []snowplanev1alpha1.ColumnDefinition{
				{Name: "ID", Type: "NUMBER(38,0)"},
				{Name: "NAME", Type: "VARCHAR(256)"},
			},
		},
	}
}

// newTestView creates a View CR referencing a Database and Schema for integration tests.
func newTestView(name, sfName, dbRefName, schemaRefName string) *snowplanev1alpha1.View {
	return &snowplanev1alpha1.View{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.ViewSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:        sfName,
			DatabaseRef: &snowplanev1alpha1.ObjectReference{Name: dbRefName},
			SchemaRef:   &snowplanev1alpha1.ObjectReference{Name: schemaRefName},
			Statement:   "SELECT 1",
		},
	}
}

// newTestWarehouse creates a Warehouse CR with sensible defaults for integration tests.
func newTestWarehouse(name, sfName string) *snowplanev1alpha1.Warehouse {
	return &snowplanev1alpha1.Warehouse{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.WarehouseSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name: sfName,
		},
	}
}

// newTestUser creates a User CR with sensible defaults for integration tests.
func newTestUser(name, sfName string) *snowplanev1alpha1.User {
	return &snowplanev1alpha1.User{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.UserSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name: sfName,
		},
	}
}

// newTestAccountRole creates an AccountRole CR with sensible defaults for integration tests.
func newTestAccountRole(name, sfName string) *snowplanev1alpha1.AccountRole {
	return &snowplanev1alpha1.AccountRole{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.AccountRoleSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name: sfName,
		},
	}
}

// newTestDatabaseRole creates a DatabaseRole CR referencing a Database for integration tests.
func newTestDatabaseRole(name, sfName, dbRefName string) *snowplanev1alpha1.DatabaseRole {
	return &snowplanev1alpha1.DatabaseRole{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.DatabaseRoleSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:        sfName,
			DatabaseRef: &snowplanev1alpha1.ObjectReference{Name: dbRefName},
		},
	}
}

// newTestGrant creates an GrantPrivilegesToAccountRole CR for a database-level privilege.
func newTestGrant(name, privilege, objectType, objectName, toRole string) *snowplanev1alpha1.GrantPrivilegesToAccountRole {
	return &snowplanev1alpha1.GrantPrivilegesToAccountRole{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.GrantPrivilegesToAccountRoleSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Privilege: privilege,
			On: snowplanev1alpha1.GrantOn{
				AccountObject: &snowplanev1alpha1.GrantOnAccountObject{
					ObjectType: objectType,
					ObjectName: objectName,
				},
			},
			AccountRole: &toRole,
		},
	}
}

// --------------------------------------------------------------------------
// Observation factory helpers — construct mock observations
// --------------------------------------------------------------------------

// databaseObservation returns a standard existing-database observation.
func databaseObservation(name, comment, owner string) *snowflake.DatabaseObservation {
	return &snowflake.DatabaseObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.DatabaseShowOutput{
			CreatedOn:     "2024-01-01",
			Name:          name,
			Kind:          "STANDARD",
			Comment:       comment,
			Owner:         owner,
			RetentionTime: 1,
		},
		Parameters: &snowflake.DatabaseParameters{
			DataRetentionTimeInDays:    ptr(int32(1)),
			MaxDataExtensionTimeInDays: ptr(int32(14)),
			DefaultDDLCollation:        "",
			ReplaceInvalidCharacters:   ptr(false),
			StorageSerializationPolicy: "COMPATIBLE",
			LogLevel:                   "OFF",
			MetricLevel:                "NONE",
			TraceLevel:                 "OFF",
		},
	}
}

// schemaObservation returns a standard existing-schema observation.
func schemaObservation(name, dbName, comment, owner string) *snowflake.SchemaObservation {
	return &snowflake.SchemaObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.SchemaShowOutput{
			CreatedOn:     "2024-01-01",
			Name:          name,
			DatabaseName:  dbName,
			Kind:          "STANDARD",
			Comment:       comment,
			Owner:         owner,
			RetentionTime: 1,
		},
		Parameters: &snowflake.SchemaParameters{
			DataRetentionTimeInDays:    ptr(int32(1)),
			MaxDataExtensionTimeInDays: ptr(int32(14)),
			DefaultDDLCollation:        "",
			ReplaceInvalidCharacters:   ptr(false),
			StorageSerializationPolicy: "COMPATIBLE",
			LogLevel:                   "OFF",
			MetricLevel:                "NONE",
			TraceLevel:                 "OFF",
		},
	}
}

// tableObservation returns a standard existing-table observation.
func tableObservation(name, dbName, schemaName, comment, owner string) *snowflake.TableObservation {
	return &snowflake.TableObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.TableShowOutput{
			CreatedOn:             "2024-01-01",
			Name:                  name,
			DatabaseName:          dbName,
			SchemaName:            schemaName,
			Kind:                  "TABLE",
			Comment:               comment,
			Owner:                 owner,
			RetentionTime:         1,
			ChangeTracking:        false,
			EnableSchemaEvolution: false,
		},
	}
}

// viewObservation returns a standard existing-view observation.
func viewObservation(name, dbName, schemaName, comment, owner, statement string, secure bool) *snowflake.ViewObservation {
	return &snowflake.ViewObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.ViewShowOutput{
			CreatedOn:      "2024-01-01",
			Name:           name,
			DatabaseName:   dbName,
			SchemaName:     schemaName,
			Comment:        comment,
			Owner:          owner,
			IsSecure:       secure,
			Text:           statement,
			ChangeTracking: false,
		},
	}
}

// warehouseObservation returns a standard existing-warehouse observation.
func warehouseObservation(name, comment, owner string) *snowflake.WarehouseObservation {
	return &snowflake.WarehouseObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.WarehouseShowOutput{
			CreatedOn:       "2024-01-01",
			Name:            name,
			State:           "STARTED",
			Type:            "STANDARD",
			Size:            "X-Small",
			Comment:         comment,
			Owner:           owner,
			AutoSuspend:     600,
			AutoResume:      true,
			MinClusterCount: 1,
			MaxClusterCount: 1,
			ScalingPolicy:   "STANDARD",
		},
		Parameters: &snowflake.WarehouseParameters{
			MaxConcurrencyLevel:             ptr(int32(8)),
			StatementQueuedTimeoutInSeconds: ptr(int32(0)),
			StatementTimeoutInSeconds:       ptr(int32(172800)),
			EnableQueryAcceleration:         ptr(false),
			QueryAccelerationMaxScaleFactor: ptr(int32(8)),
		},
	}
}

// userObservation returns a standard existing-user observation.
func userObservation(name, comment, owner string) *snowflake.UserObservation {
	return &snowflake.UserObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.UserShowOutput{
			CreatedOn:   "2024-01-01",
			Name:        name,
			LoginName:   name,
			DisplayName: name,
			Comment:     comment,
			Owner:       owner,
			Type:        "PERSON",
			DefaultRole: "PUBLIC",
		},
		DescribeOutput: &snowflake.UserDescribeOutput{},
	}
}

// accountRoleObservation returns a standard existing-account-role observation.
func accountRoleObservation(name, comment, owner string) *snowflake.AccountRoleObservation {
	return &snowflake.AccountRoleObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.AccountRoleShowOutput{
			CreatedOn: "2024-01-01",
			Name:      name,
			Comment:   comment,
			Owner:     owner,
		},
	}
}

// databaseRoleObservation returns a standard existing-database-role observation.
func databaseRoleObservation(name, dbName, comment, owner string) *snowflake.DatabaseRoleObservation {
	return &snowflake.DatabaseRoleObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.DatabaseRoleShowOutput{
			CreatedOn:    "2024-01-01",
			Name:         name,
			DatabaseName: dbName,
			Comment:      comment,
			Owner:        owner,
		},
	}
}

// grantObservation returns a standard existing-grant observation.
func grantObservation(privilege, grantedOn, objectName, grantedTo, granteeName string, grantOption bool) *snowflake.GrantObservation {
	return &snowflake.GrantObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.GrantShowOutput{
			CreatedOn:   "2024-01-01",
			Privilege:   privilege,
			GrantedOn:   grantedOn,
			Name:        objectName,
			GrantedTo:   grantedTo,
			GranteeName: granteeName,
			GrantOption: grantOption,
		},
	}
}

// --------------------------------------------------------------------------
// Setup helpers — create prerequisite resources and wait for Ready
// --------------------------------------------------------------------------

// A timeout or authorization failure cannot confirm deletion.
func isDeleted(key client.ObjectKey, obj client.Object) bool {
	return apierrors.IsNotFound(k8sClient.Get(ctx, key, obj))
}

// Register cleanup on creation. Testing runs callbacks in reverse order, so
// children retain their schema and database until their own finalizers finish.
func createReadyParent(t *testing.T, parent interface {
	client.Object
	conditions.ConditionedObject
}) {
	t.Helper()
	require.NoError(t, k8sClient.Create(ctx, parent))
	key := client.ObjectKeyFromObject(parent)
	t.Cleanup(func() {
		require.NoError(t, client.IgnoreNotFound(k8sClient.Delete(ctx, parent)))
		require.Eventually(t, func() bool { return isDeleted(key, parent) }, defaultTimeout, defaultInterval, "parent %s should be deleted", key)
	})
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, key, parent) == nil && conditions.IsTrue(parent, snowplanev1alpha1.TypeReady)
	}, defaultTimeout, defaultInterval, "parent %s should become Ready", key)
}

func setupReadyDatabase(t *testing.T, dbK8sName, sfDBName string) {
	t.Helper()

	var dbCreated atomic.Bool

	dbMockSvc.SetObserve(func(_ context.Context, id snowflake.AccountObjectIdentifier) (*snowflake.DatabaseObservation, error) {
		if id.Name() == sfDBName && dbCreated.Load() {
			return databaseObservation(sfDBName, "", "SYSADMIN"), nil
		}

		return &snowflake.DatabaseObservation{Exists: false}, nil
	})

	dbMockSvc.SetCreate(func(_ context.Context, opts snowflake.CreateDatabaseOptions) error {
		if opts.Name.Name() == sfDBName {
			dbCreated.Store(true)
		}

		return nil
	})

	dbMockSvc.SetDrop(func(_ context.Context, _ snowflake.AccountObjectIdentifier) error { return nil })
	createReadyParent(t, newTestDatabase(dbK8sName, sfDBName))
}

func setupReadyDatabaseAndSchema(t *testing.T, dbK8sName, sfDBName, schemaK8sName, sfSchemaName string) {
	t.Helper()
	setupReadyDatabase(t, dbK8sName, sfDBName)

	var schemaCreated atomic.Bool

	schemaMockSvc.SetObserve(func(_ context.Context, id snowflake.DatabaseObjectIdentifier) (*snowflake.SchemaObservation, error) {
		if schemaCreated.Load() {
			return schemaObservation(sfSchemaName, sfDBName, "", "SYSADMIN"), nil
		}

		return &snowflake.SchemaObservation{Exists: false}, nil
	})

	schemaMockSvc.SetCreate(func(_ context.Context, _ snowflake.CreateSchemaOptions) error {
		schemaCreated.Store(true)

		return nil
	})

	schemaMockSvc.SetDrop(func(_ context.Context, _ snowflake.DatabaseObjectIdentifier) error { return nil })
	createReadyParent(t, newTestSchema(schemaK8sName, sfSchemaName, dbK8sName))
}

// --------------------------------------------------------------------------
// CR factory helpers — ExternalVolume, CortexSearchService, GitRepository,
// Streamlit
// --------------------------------------------------------------------------

// newTestExternalVolume creates an ExternalVolume CR with sensible defaults for integration tests.
func newTestExternalVolume(name, sfName string) *snowplanev1alpha1.ExternalVolume {
	return &snowplanev1alpha1.ExternalVolume{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.ExternalVolumeSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name: sfName,
			StorageLocations: []snowplanev1alpha1.ExternalVolumeStorageLocation{
				{
					Name:            "loc1",
					StorageProvider: "S3",
					StorageBaseURL:  "s3://my-bucket/path/",
				},
			},
		},
	}
}

// newTestCortexSearchService creates a CortexSearchService CR with sensible defaults for integration tests.
func newTestCortexSearchService(name, sfName, dbRefName, schemaRefName string) *snowplanev1alpha1.CortexSearchService {
	return &snowplanev1alpha1.CortexSearchService{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.CortexSearchServiceSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:          sfName,
			DatabaseRef:   &snowplanev1alpha1.ObjectReference{Name: dbRefName},
			SchemaRef:     &snowplanev1alpha1.ObjectReference{Name: schemaRefName},
			WarehouseName: ptr("TEST_WH"),
			On:            "TEXT_COL",
			TargetLag:     "1 hour",
			Query:         "SELECT TEXT_COL FROM my_table",
		},
	}
}

// newTestGitRepository creates a GitRepository CR with sensible defaults for integration tests.
func newTestGitRepository(name, sfName, dbRefName, schemaRefName string) *snowplanev1alpha1.GitRepository {
	return &snowplanev1alpha1.GitRepository{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.GitRepositorySpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:           sfName,
			DatabaseRef:    &snowplanev1alpha1.ObjectReference{Name: dbRefName},
			SchemaRef:      &snowplanev1alpha1.ObjectReference{Name: schemaRefName},
			Origin:         "https://github.com/example/repo.git",
			APIIntegration: "my_api_integration",
		},
	}
}

// newTestStreamlit creates a Streamlit CR with sensible defaults for integration tests.
func newTestStreamlit(name, sfName, dbRefName, schemaRefName string) *snowplanev1alpha1.Streamlit {
	return &snowplanev1alpha1.Streamlit{
		ObjectMeta: ctrl.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: snowplanev1alpha1.StreamlitSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				ProviderRef: snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:          sfName,
			DatabaseRef:   &snowplanev1alpha1.ObjectReference{Name: dbRefName},
			SchemaRef:     &snowplanev1alpha1.ObjectReference{Name: schemaRefName},
			WarehouseName: ptr("TEST_WH"),
			MainFile:      ptr("main.py"),
		},
	}
}

// --------------------------------------------------------------------------
// Observation factory helpers — ExternalVolume, CortexSearchService,
// GitRepository, Streamlit
// --------------------------------------------------------------------------

// externalVolumeObservation returns a standard existing-external-volume observation.
func externalVolumeObservation(name, comment string, allowWrites bool) *snowflake.ExternalVolumeObservation {
	return &snowflake.ExternalVolumeObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.ExternalVolumeShowOutput{
			Name:        name,
			AllowWrites: allowWrites,
			Comment:     comment,
		},
		StorageLocationNames: []string{"loc1"},
	}
}

// cortexSearchServiceObservation returns a standard existing-cortex-search-service observation.
func cortexSearchServiceObservation(name, dbName, schemaName, on, targetLag, query, comment string) *snowflake.CortexSearchServiceObservation {
	return &snowflake.CortexSearchServiceObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.CortexSearchServiceShowOutput{
			CreatedOn:    "2024-01-01",
			Name:         name,
			DatabaseName: dbName,
			SchemaName:   schemaName,
			TargetLag:    targetLag,
			Comment:      comment,
			SearchColumn: on,
			Definition:   query,
		},
		DescribeOutput: &snowplanev1alpha1.CortexSearchServiceDescribeOutput{
			IndexingState: "ACTIVE",
			ServingState:  "READY",
		},
	}
}

// gitRepositoryObservation returns a standard existing-git-repository observation.
func gitRepositoryObservation(name, dbName, schemaName, origin, apiIntegration, owner string) *snowflake.GitRepositoryObservation {
	return &snowflake.GitRepositoryObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.GitRepositoryShowOutput{
			CreatedOn:      "2024-01-01",
			Name:           name,
			DatabaseName:   dbName,
			SchemaName:     schemaName,
			Origin:         origin,
			APIIntegration: apiIntegration,
			Owner:          owner,
		},
	}
}

// streamlitObservation returns a standard existing-streamlit observation.
func streamlitObservation(name, dbName, schemaName, owner, mainFile string) *snowflake.StreamlitObservation {
	return &snowflake.StreamlitObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.StreamlitShowOutput{
			CreatedOn:      "2024-01-01",
			Name:           name,
			DatabaseName:   dbName,
			SchemaName:     schemaName,
			Owner:          owner,
			QueryWarehouse: "TEST_WH",
		},
		DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{
			MainFile: mainFile,
			Name:     name,
		},
	}
}
