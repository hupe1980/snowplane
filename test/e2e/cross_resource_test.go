//go:build e2e

package e2e

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func requireRetainedParents(t *testing.T, database, schema string) {
	t.Helper()
	require.True(t, sfExists(t, "DATABASES", database), "database should be retained")
	require.NoError(t, liveRun.Record("retained", "databases", database))
	require.True(t, sfExistsInDB(t, "SCHEMAS", database, schema), "schema should be retained")
	require.NoError(t, liveRun.Record("retained", "schemas", schema))
}

func TestCrossResource_DatabaseSchemaRole(t *testing.T) {
	dbSFName := uniqueName("XREF_DB")
	dbName := k8sName(dbSFName)
	dbCleanup := createCR(t, gvrDatabase, newDatabaseCR(dbName, dbSFName, "cross-resource test"))
	defer dbCleanup()
	waitForReady(t, gvrDatabase, dbName)
	require.True(t, sfExists(t, "DATABASES", dbSFName))

	schemaSFName := uniqueName("XREF_SCHEMA")
	schemaName := k8sName(schemaSFName)
	schemaCleanup := createCR(t, gvrSchema, newSchemaCR(schemaName, schemaSFName, dbName, "cross-ref schema"))
	defer schemaCleanup()
	waitForReady(t, gvrSchema, schemaName)
	require.True(t, sfExistsInDB(t, "SCHEMAS", dbSFName, schemaSFName))

	schemaFQN := getStatusField(t, gvrSchema, schemaName, "fullyQualifiedName")
	require.Contains(t, schemaFQN, dbSFName)
	require.Contains(t, schemaFQN, schemaSFName)

	roleSFName := uniqueName("XREF_DROLE")
	roleName := k8sName(roleSFName)
	roleCleanup := createCR(t, gvrDatabaseRole, newDatabaseRoleCR(roleName, roleSFName, dbName, "cross-ref role"))
	defer roleCleanup()
	waitForReady(t, gvrDatabaseRole, roleName)
	require.True(t, sfExistsInDB(t, "DATABASE ROLES", dbSFName, roleSFName))

	// Delete in reverse order
	deleteCR(t, gvrDatabaseRole, roleName)
	waitForCRDeleted(t, gvrDatabaseRole, roleName)

	deleteCR(t, gvrSchema, schemaName)
	waitForCRDeleted(t, gvrSchema, schemaName)

	deleteCR(t, gvrDatabase, dbName)
	waitForCRDeleted(t, gvrDatabase, dbName)

	requireRetainedParents(t, dbSFName, schemaSFName)
	require.False(t, sfExistsInDB(t, "DATABASE ROLES", dbSFName, roleSFName))
}

func TestCrossResource_FullStack(t *testing.T) {
	whSFName := uniqueName("XREF_FULL_WH")
	whName := k8sName(whSFName)
	whCleanup := createCR(t, gvrWarehouse, newWarehouseCR(whName, whSFName, "full stack wh"))
	defer whCleanup()
	waitForReady(t, gvrWarehouse, whName)

	dbSFName := uniqueName("XREF_FULL_DB")
	dbName := k8sName(dbSFName)
	dbCleanup := createCR(t, gvrDatabase, newDatabaseCR(dbName, dbSFName, "full stack test"))
	defer dbCleanup()
	waitForReady(t, gvrDatabase, dbName)

	schemaSFName := uniqueName("XREF_FULL_SCH")
	schemaName := k8sName(schemaSFName)
	schemaCleanup := createCR(t, gvrSchema, newSchemaCR(schemaName, schemaSFName, dbName, "full stack schema"))
	defer schemaCleanup()
	waitForReady(t, gvrSchema, schemaName)

	tableSFName := uniqueName("XREF_FULL_TBL")
	tableName := k8sName(tableSFName)
	tableCleanup := createCR(t, gvrTable, newTableCR(tableName, tableSFName, dbName, schemaName))
	defer tableCleanup()
	waitForReady(t, gvrTable, tableName)
	tableFQN, ok := getStatusField(t, gvrTable, tableName, "fullyQualifiedName").(string)
	require.True(t, ok)
	require.NotEmpty(t, tableFQN)

	streamSFName := uniqueName("XREF_FULL_STR")
	streamName := k8sName(streamSFName)
	streamCleanup := createCR(t, gvrStreamOnTable, newStreamOnTableCR(streamName, streamSFName, dbName, schemaName, tableFQN))
	defer streamCleanup()
	waitForReady(t, gvrStreamOnTable, streamName)

	taskSFName := uniqueName("XREF_FULL_TSK")
	taskName := k8sName(taskSFName)
	taskCleanup := createCR(t, gvrTask, newTaskCR(taskName, taskSFName, dbName, schemaName, whSFName, "SELECT 1"))
	defer taskCleanup()
	waitForReady(t, gvrTask, taskName)

	roleSFName := uniqueName("XREF_FULL_ROLE")
	roleName := k8sName(roleSFName)
	roleCleanup := createCR(t, gvrAccountRole, newAccountRoleCR(roleName, roleSFName, "full stack role"))
	defer roleCleanup()
	waitForReady(t, gvrAccountRole, roleName)

	grantName := roleName + "-usage"
	grantCR := newGrantPrivilegesToAccountRoleCR(grantName, "USAGE", roleSFName, map[string]interface{}{
		"accountObject": map[string]interface{}{
			"objectType": "DATABASE",
			"objectName": dbSFName,
		},
	})
	grantCleanup := createCR(t, gvrGrantPrivilegesToAccountRole, grantCR)
	defer grantCleanup()
	waitForReady(t, gvrGrantPrivilegesToAccountRole, grantName)

	// Verify all exist
	require.True(t, sfExists(t, "DATABASES", dbSFName))
	require.True(t, sfExistsInDB(t, "SCHEMAS", dbSFName, schemaSFName))
	require.True(t, sfExistsInSchema(t, "TABLES", dbSFName, schemaSFName, tableSFName))
	require.True(t, sfExistsInSchema(t, "STREAMS", dbSFName, schemaSFName, streamSFName))
	require.True(t, sfExistsInSchema(t, "TASKS", dbSFName, schemaSFName, taskSFName))
	require.True(t, sfGrantExists(t, roleSFName, "USAGE", "DATABASE", dbSFName))

	// Delete in reverse dependency order
	deleteCR(t, gvrGrantPrivilegesToAccountRole, grantName)
	waitForCRDeleted(t, gvrGrantPrivilegesToAccountRole, grantName)
	require.False(t, sfGrantExists(t, roleSFName, "USAGE", "DATABASE", dbSFName))
	deleteCR(t, gvrAccountRole, roleName)
	waitForCRDeleted(t, gvrAccountRole, roleName)
	deleteCR(t, gvrTask, taskName)
	waitForCRDeleted(t, gvrTask, taskName)
	deleteCR(t, gvrStreamOnTable, streamName)
	waitForCRDeleted(t, gvrStreamOnTable, streamName)
	deleteCR(t, gvrTable, tableName)
	waitForCRDeleted(t, gvrTable, tableName)
	deleteCR(t, gvrSchema, schemaName)
	waitForCRDeleted(t, gvrSchema, schemaName)
	deleteCR(t, gvrDatabase, dbName)
	waitForCRDeleted(t, gvrDatabase, dbName)
	deleteCR(t, gvrWarehouse, whName)
	waitForCRDeleted(t, gvrWarehouse, whName)

	requireRetainedParents(t, dbSFName, schemaSFName)
	require.False(t, sfExistsInSchema(t, "TABLES", dbSFName, schemaSFName, tableSFName))
	require.False(t, sfExistsInSchema(t, "STREAMS", dbSFName, schemaSFName, streamSFName))
	require.False(t, sfExistsInSchema(t, "TASKS", dbSFName, schemaSFName, taskSFName))
	require.False(t, sfExists(t, "ROLES", roleSFName))
	require.False(t, sfExists(t, "WAREHOUSES", whSFName))
}
